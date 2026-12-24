// Package network simulates a slow connection to the internet, or none at all.
//
// It does what the network conditions of Chrome DevTools do: each request waits a
// while before it goes out, and the bodies pass only so many bytes in a second. All
// requests share that speed, as they would share one phone line. So two downloads at
// the same time take twice as long.
package network

import (
	"context"
	"errors"
	"fmt"
	"math"
	"net"
	"slices"
	"strconv"
	"strings"
	"sync"
	"sync/atomic"
	"time"

	"github.com/Prateeks16/trafficmcp/internal/hosts"
)

// Settings say how slow the network is. The zero value means that nothing is slowed.
type Settings struct {
	Preset   string   `json:"preset"` // the ID of one of Presets, Custom, or "" if it is off
	DelayMS  int      `json:"delay_ms"`
	DownKbps int      `json:"down_kbps"` // 1 is 1000 bits in a second; 0 means no limit
	UpKbps   int      `json:"up_kbps"`
	Hosts    []string `json:"hosts"` // which ones to slow down, as patterns; none means all
}

// The presets that are not only numbers.
const (
	Offline = "offline"
	Custom  = "custom" // numbers of the user
)

// Preset is a network with a name.
type Preset struct {
	ID       string `json:"id"`
	Name     string `json:"name"`
	DelayMS  int    `json:"delay_ms"`
	DownKbps int    `json:"down_kbps"`
	UpKbps   int    `json:"up_kbps"`
}

// Presets has the numbers of Chrome DevTools for Slow 3G (today it calls that one
// "3G") and Slow 4G (once "Fast 3G"):
// https://github.com/ChromeDevTools/devtools-frontend/blob/main/front_end/core/sdk/NetworkManager.ts
//
// They are not those of the network itself. To open a connection takes several
// round trips, which a proxy cannot slow down one by one. So DevTools takes a delay
// that is some times longer (150 ms become 562), and 80 or 90 percent of the speed.
//
// DevTools has nothing in between. For 3G, the network is the one of WebPageTest
// (300 ms, 1600 kbit/s down, 768 up), changed in the same way as Slow 4G:
// https://github.com/catchpoint/WebPageTest/blob/master/www/settings/connectivity.ini.sample
var Presets = []Preset{
	{ID: Offline, Name: "Offline"},
	{ID: "slow-3g", Name: "Slow 3G", DelayMS: 2000, DownKbps: 400, UpKbps: 400},
	{ID: "3g", Name: "3G", DelayMS: 1125, DownKbps: 1440, UpKbps: 691},
	{ID: "slow-4g", Name: "Slow 4G", DelayMS: 562, DownKbps: 1440, UpKbps: 675},
}

// The highest numbers. The speed is about that of a fast cable, and more than a
// proxy can pass on.
const (
	maxDelayMS = 60_000
	maxKbps    = 10_000_000
	maxHosts   = 100
)

// check fills in the numbers of a preset, and refuses what makes no sense.
func (s *Settings) check() error {
	names := []string{}
	for _, pattern := range s.Hosts {
		pattern = strings.Trim(strings.TrimSpace(pattern), "[]") // of an IPv6 address
		if pattern == "" {
			continue
		}
		_, _, noPort := net.SplitHostPort(pattern)
		if noPort == nil || strings.ContainsAny(strings.TrimPrefix(pattern, "*."), "*/ \t\r\n") || len(pattern) > 260 {
			return fmt.Errorf("%.100q is no host. Write it without a port, like example.com or *.example.com", pattern)
		}
		names = append(names, pattern)
	}
	if len(names) > maxHosts {
		return fmt.Errorf("more than %d hosts", maxHosts)
	}
	s.Hosts = names

	switch s.Preset {
	case "":
		*s = Settings{Hosts: names}
		return nil
	case Custom:
		if s.DelayMS < 0 || s.DelayMS > maxDelayMS {
			return fmt.Errorf("the delay must be 0 to %d ms", maxDelayMS)
		}
		if min(s.DownKbps, s.UpKbps) < 0 || max(s.DownKbps, s.UpKbps) > maxKbps {
			return fmt.Errorf("a speed must be 1 to %d kbit/s, or 0 for no limit", maxKbps)
		}
		if s.DelayMS == 0 && s.DownKbps == 0 && s.UpKbps == 0 {
			return errors.New("give a delay or a speed, or nothing would be slower")
		}
		return nil
	}
	for _, p := range Presets {
		if p.ID == s.Preset {
			s.DelayMS, s.DownKbps, s.UpKbps = p.DelayMS, p.DownKbps, p.UpKbps
			return nil
		}
	}
	return fmt.Errorf("unknown network %.40q. Use offline, slow-3g, 3g, slow-4g, or numbers such as delay=300,down=1000,up=500", s.Preset)
}

// String names the network and its numbers.
func (s Settings) String() string {
	name := "Own numbers"
	for _, p := range Presets {
		if p.ID == s.Preset {
			name = p.Name
		}
	}
	switch s.Preset {
	case "":
		return "Off"
	case Offline:
		return name
	}
	speed := func(kbps int) string {
		if kbps == 0 {
			return "no limit"
		}
		return fmt.Sprintf("%d kbit/s", kbps)
	}
	return fmt.Sprintf("%s (%d ms delay, down %s, up %s)", name, s.DelayMS, speed(s.DownKbps), speed(s.UpKbps))
}

// Parse reads the name of a preset, or numbers: "delay=300,down=1000,up=500". The
// hosts are separated by commas.
func Parse(text, hostList string) (Settings, error) {
	s := Settings{Preset: strings.ToLower(strings.TrimSpace(text)), Hosts: strings.Split(hostList, ",")}
	if strings.Contains(s.Preset, "=") {
		numbers := map[string]*int{"delay": &s.DelayMS, "down": &s.DownKbps, "up": &s.UpKbps}
		for part := range strings.SplitSeq(s.Preset, ",") {
			name, value, _ := strings.Cut(strings.TrimSpace(part), "=")
			number, err := strconv.Atoi(value)
			if numbers[name] == nil || err != nil {
				return Settings{}, fmt.Errorf("%q is not like delay=300 (in ms), down=1000 or up=500 (in kbit/s)", part)
			}
			*numbers[name] = number
		}
		s.Preset = Custom
	}
	err := s.check()
	return s, err
}

// Network is the simulated network. It can be changed at any time, also while
// something passes through it. It is safe for concurrent use.
type Network struct {
	mu      sync.Mutex // for writers
	current atomic.Pointer[Link]
}

// New returns a network that slows nothing.
func New() *Network {
	n := new(Network)
	n.current.Store(&Link{next: make(chan struct{})})
	return n
}

// Set changes the network. Everything that waits goes on with the new settings.
func (n *Network) Set(s Settings) (Settings, error) {
	if err := s.check(); err != nil {
		return Settings{}, err
	}
	n.mu.Lock()
	defer n.mu.Unlock()
	old := n.current.Load()
	n.current.Store(&Link{
		Settings: s, version: old.version + 1, next: make(chan struct{}),
		directions: [2]limiter{{rate: bytesPerSecond(s.DownKbps)}, {rate: bytesPerSecond(s.UpKbps)}},
	})
	close(old.next)
	return s, nil
}

func bytesPerSecond(kbps int) float64 { return float64(kbps) * 1000 / 8 }

// Now returns the settings, a number that goes up with every change, and a channel
// that gets closed at the next one.
func (n *Network) Now() (s Settings, version int, next <-chan struct{}) {
	link := n.current.Load()
	return link.Settings, link.version, link.next
}

// On reports whether any host is slowed.
func (n *Network) On() bool { return n.current.Load().Preset != "" }

// For returns the link that leads to a host ("host:port"), or nil if that is not
// slowed. While the network is off, this costs next to nothing.
func (n *Network) For(authority string) *Link {
	link := n.current.Load()
	if link.Preset == "" {
		return nil
	}
	if len(link.Hosts) == 0 {
		return link
	}
	name := hosts.Name(authority)
	if slices.ContainsFunc(link.Hosts, func(pattern string) bool { return hosts.Match(name, pattern) }) {
		return link
	}
	return nil
}

// Direction is one way through a link.
type Direction int

const (
	Down Direction = iota
	Up
)

// Link is a network with fixed settings.
type Link struct {
	Settings
	version    int
	next       chan struct{} // closed when other settings take over
	directions [2]limiter
}

// ErrOffline is why nothing passes when the network is offline.
var ErrOffline = errors.New("the simulated network of trafficmcp is offline")

// Delay waits as long as a request takes to get to its server and back.
func (l *Link) Delay(ctx context.Context) error {
	if l.Preset == Offline {
		return ErrOffline
	}
	l.sleep(ctx, time.Duration(l.DelayMS)*time.Millisecond)
	return nil
}

// Piece is how many bytes to pass on at once: what takes about 50 ms. Larger
// pieces would come in jerks, and hold up the other transfers for long.
func (l *Link) Piece(d Direction) int {
	const usual = 32 << 10
	rate := l.directions[d].rate
	if rate == 0 {
		return usual
	}
	return int(math.Ceil(min(usual, rate/20)))
}

// Pass waits until this many bytes are through. It must not be more than a Piece.
func (l *Link) Pass(ctx context.Context, d Direction, bytes int) error {
	if l.Preset == Offline {
		return ErrOffline
	}
	if wait := l.directions[d].reserve(bytes, time.Now()); wait > 0 {
		l.sleep(ctx, wait)
	}
	return nil
}

// sleep ends early if ctx ends, or if the settings change.
func (l *Link) sleep(ctx context.Context, d time.Duration) {
	timer := time.NewTimer(d)
	defer timer.Stop()
	select {
	case <-timer.C:
	case <-ctx.Done():
	case <-l.next:
	}
}

// limiter hands out the time of one direction, as if all bytes went over one wire,
// one after the other. Nobody waits while holding its lock.
type limiter struct {
	rate float64 // bytes in a second, or 0 for no limit

	mu   sync.Mutex
	free time.Time // when the wire is done with all bytes until now
}

// catchUp is how far free can lie in the past. Timers wake us up some milliseconds
// late, and without this, the speed would be lower than it should.
const catchUp = 20 * time.Millisecond

// reserve returns how long it takes from now until these bytes are through.
func (l *limiter) reserve(bytes int, now time.Time) time.Duration {
	if l.rate == 0 || bytes == 0 {
		return 0
	}
	l.mu.Lock()
	defer l.mu.Unlock()
	if earliest := now.Add(-catchUp); l.free.Before(earliest) {
		l.free = earliest
	}
	l.free = l.free.Add(time.Duration(float64(bytes) / l.rate * float64(time.Second)))
	return l.free.Sub(now)
}
