package rules

import (
	"errors"
	"fmt"
	"net"
	"net/url"
	"slices"
	"sync"
	"sync/atomic"

	"github.com/Prateeks16/trafficmcp/internal/hosts"
	"github.com/Prateeks16/trafficmcp/internal/loopback"
	"github.com/Prateeks16/trafficmcp/internal/redact"
)

// Set is the ordered list of all rules. It is safe for concurrent use: the proxy
// reads a finished list that never changes, and every change makes a new one.
type Set struct {
	mask    *redact.Redactor
	current atomic.Pointer[state]

	reserved []string // the ports, see Reserve

	mu     sync.Mutex // one change at a time
	lastID int        // IDs are never used twice, or an old one could hit a new rule
}

// Reserve names our own "host:port" addresses, before anybody uses the set. No
// rule of an agent can send requests there, and no replay gets there: the API
// would take them for the user, who can do everything. This is a check of what
// is written. The engine has another one, for the address that it connects to.
func (s *Set) Reserve(addresses ...string) {
	for _, address := range addresses {
		_, port, _ := net.SplitHostPort(address)
		s.reserved = append(s.reserved, port)
	}
}

// Reserved reports whether an address leads to one of our own. Every name of
// this machine counts, because they all lead to the same place.
func (s *Set) Reserved(address *url.URL) bool {
	return loopback.LeadsHere(address.Host) && slices.Contains(s.reserved, portOf(address))
}

// check also looks at what depends on the set.
func (s *Set) check(r *Rule) error {
	if err := r.check(); err != nil {
		return err
	}
	if r.By == Agent && s.Reserved(&url.URL{Host: r.Match.Host}) {
		return wrong("match.host", "this is the address of trafficmcp itself")
	}
	if r.By == Agent && r.Actions.MapRemote != "" {
		if target, err := parseRemote(r.Actions.MapRemote); err != nil || s.Reserved(target) {
			return wrong("actions.map_remote", "this is the address of trafficmcp itself")
		}
	}
	return nil
}

// state is the list at one moment. Nobody changes it.
type state struct {
	all     []Rule
	active  []*Active     // the ones that are on, in the same order
	version int           // goes up with every change
	next    chan struct{} // closed when there is a newer state
}

// NewSet returns an empty list. mask hides secrets from the rules of agents.
func NewSet(mask *redact.Redactor) *Set {
	s := &Set{mask: mask}
	s.current.Store(&state{next: make(chan struct{})})
	return s
}

// Mask returns what hides secrets from agents.
func (s *Set) Mask() *redact.Redactor { return s.mask }

// Match returns the rules for a request, from top to bottom. The first one that
// answers it is the last one in the list. Those of agents never match a request
// to trafficmcp itself.
func (s *Set) Match(r Request) []*Active {
	var found []*Active
	for _, rule := range s.current.Load().active {
		if !rule.matches(r) {
			continue
		}
		if rule.By == Agent && s.Reserved(r.URL) {
			continue // or an agent could change what our own page shows to the user
		}
		found = append(found, rule)
		if rule.Answers() {
			break
		}
	}
	return found
}

// InUse reports whether any rule is on.
func (s *Set) InUse() bool { return len(s.current.Load().active) > 0 }

// MayDivert reports whether a rule could keep a request for this "host:port"
// away from its server. Then nobody should connect to that server too early.
func (s *Set) MayDivert(authority string) bool {
	for _, rule := range s.current.Load().active {
		if rule.Actions.diverts() && rule.matchesHost(hosts.Name(authority), portOf(&url.URL{Scheme: "https", Host: authority})) {
			return true
		}
	}
	return false
}

// List returns all rules. They are shared, so do not change what is in them.
func (s *Set) List() []Rule { return slices.Clone(s.current.Load().all) }

// Get returns one rule. Do not change what is in it.
func (s *Set) Get(id string) (Rule, bool) {
	all := s.current.Load().all
	if i := indexOf(all, id); i >= 0 {
		return all[i], true
	}
	return Rule{}, false
}

// Changes returns how many rules are on, a number that goes up with every
// change, and a channel that is closed at the next one.
func (s *Set) Changes() (active, version int, next <-chan struct{}) {
	now := s.current.Load()
	return len(now.active), now.version, now.next
}

// ErrNotFound means that there is no rule with this ID.
var ErrNotFound = errors.New("there is no such rule")

// ErrNotYours means that an agent wanted to change a rule of the user.
var ErrNotYours = errors.New("the user made this rule, and only the user can change it")

// Usual is the place where Add puts a rule by itself: a new one of the user on
// top, so that it works even if an older one is for the same requests. Rules of
// agents go below all rules of the user, which so stay in charge.
const Usual = -1

// Add checks a rule and puts it into the list. It returns the rule as stored.
func (s *Set) Add(r Rule, at int) (Rule, error) {
	if err := s.check(&r); err != nil {
		return Rule{}, err
	}
	err := s.change(func(all []Rule) ([]Rule, error) {
		if err := checkCount(all, r.By); err != nil {
			return nil, err
		}
		if at < 0 {
			at = 0
			if r.By == Agent {
				at = belowUser(all)
			}
		}
		r.ID = s.newID()
		return slices.Insert(all, min(at, len(all)), r), nil
	})
	return r, err
}

// Restore brings a deleted rule back to its place. If its file is gone meanwhile,
// it comes back switched off, and the user can see what is wrong with it.
func (s *Set) Restore(r Rule, at int) (Rule, error) {
	back, err := s.Add(r, at)
	var problem *FieldError
	if errors.As(err, &problem) && problem.Field == fileField {
		r.Off = true
		return s.Add(r, at)
	}
	return back, err
}

func checkCount(all []Rule, by Maker) error {
	if len(all) >= MaxRules {
		return fmt.Errorf("there are already %d rules, which is the limit", MaxRules)
	}
	if by == Agent && countOf(all, Agent) >= MaxAgentRules {
		return fmt.Errorf("agents already have %d rules, which is the limit; delete some first", MaxAgentRules)
	}
	return nil
}

func countOf(all []Rule, by Maker) int {
	count := 0
	for _, r := range all {
		if r.By == by {
			count++
		}
	}
	return count
}

// belowUser returns the index after the last rule of the user.
func belowUser(all []Rule) int {
	for i := len(all) - 1; i >= 0; i-- {
		if all[i].By == User {
			return i + 1
		}
	}
	return 0
}

// Replace puts another rule in the place of an old one, under the same ID. An
// agent can replace only the rules of agents.
func (s *Set) Replace(id string, r Rule) (Rule, error) {
	if err := s.check(&r); err != nil {
		return Rule{}, err
	}
	r.ID = id
	err := s.changeOne(id, r.By, func(all []Rule, i int) ([]Rule, error) {
		all[i] = r
		return all, nil
	})
	return r, err
}

// Switch turns a rule on or off for the user. It still counts as made by whoever
// made it.
func (s *Set) Switch(id string, on bool) error {
	return s.changeOne(id, User, func(all []Rule, i int) ([]Rule, error) {
		all[i].Off = !on
		return all, all[i].check() // the file of map local can be gone by now
	})
}

// Move puts a rule at another index.
func (s *Set) Move(id string, to int) error {
	return s.changeOne(id, User, func(all []Rule, i int) ([]Rule, error) {
		r := all[i]
		all = slices.Delete(all, i, i+1)
		return slices.Insert(all, min(max(to, 0), len(all)), r), nil
	})
}

// Delete removes a rule, and returns it with the index that it had. An agent can
// delete only the rules of agents.
func (s *Set) Delete(id string, by Maker) (deleted Rule, index int, err error) {
	err = s.changeOne(id, by, func(all []Rule, i int) ([]Rule, error) {
		deleted, index = all[i], i
		return slices.Delete(all, i, i+1), nil
	})
	return deleted, index, err
}

// Import adds rules below all others: every one of them, or none if there is a
// mistake in any.
func (s *Set) Import(list []Rule) error {
	list = slices.Clone(list)
	return s.change(func(all []Rule) ([]Rule, error) {
		for i := range list {
			err := s.check(&list[i])
			if err == nil {
				err = checkCount(all, list[i].By)
			}
			if err != nil {
				return nil, inRule(i, list[i].Name, err)
			}
			list[i].ID = s.newID()
			all = append(all, list[i])
		}
		return all, nil
	})
}

func (s *Set) newID() string {
	s.lastID++
	return fmt.Sprintf("r%d", s.lastID)
}

func (s *Set) changeOne(id string, by Maker, edit func(all []Rule, i int) ([]Rule, error)) error {
	return s.change(func(all []Rule) ([]Rule, error) {
		i := indexOf(all, id)
		if i < 0 {
			return nil, ErrNotFound
		}
		if by == Agent && all[i].By != Agent {
			return nil, ErrNotYours
		}
		return edit(all, i)
	})
}

// change lets edit work on a copy of the list, and makes the result current.
func (s *Set) change(edit func(all []Rule) ([]Rule, error)) error {
	s.mu.Lock()
	defer s.mu.Unlock()
	old := s.current.Load()
	all, err := edit(slices.Clone(old.all))
	if err != nil {
		return err
	}
	now := &state{all: all, version: old.version + 1, next: make(chan struct{})}
	for _, r := range all {
		if !r.Off {
			now.active = append(now.active, activate(r, s.mask))
		}
	}
	s.current.Store(now)
	close(old.next)
	return nil
}

func indexOf(all []Rule, id string) int {
	return slices.IndexFunc(all, func(r Rule) bool { return r.ID == id })
}
