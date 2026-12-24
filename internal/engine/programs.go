package engine

import (
	"strings"
	"sync"
	"time"

	"github.com/lqqyt2423/go-mitmproxy/proxy"

	"github.com/Prateeks16/trafficmcp/internal/process"
	"github.com/Prateeks16/trafficmcp/internal/store"
)

// programs knows which program is behind each connection to the proxy. It asks
// once for each connection, as soon as that is there: a program such as curl ends
// right after it has its answer.
type programs struct {
	proxy.BaseAddon
	byConn    sync.Map // the *store.Sender of each connection, by its ID
	byAddress sync.Map // the same, by the address of the client, while it is connected
}

func (p *programs) ClientConnected(client *proxy.ClientConn) {
	from, to, now := client.Conn.RemoteAddr(), client.Conn.LocalAddr(), time.Now()
	sender := store.FindSender(func() store.Process { return behind(process.At(from, to, now)) })
	p.byConn.Store(client.Id, sender)
	p.byAddress.Store(from.String(), sender)
}

// ClientDisconnected forgets a connection. But an exchange can fail because its
// client has left, and is stored a moment after that.
func (p *programs) ClientDisconnected(client *proxy.ClientConn) {
	if sender, ok := p.byConn.Load(client.Id); ok {
		p.byAddress.CompareAndDelete(client.Conn.RemoteAddr().String(), sender)
	}
	id := client.Id // the connection itself has large buffers, which must not wait too
	time.AfterFunc(time.Minute, func() { p.byConn.Delete(id) })
}

// of returns who sends the requests of a connection, or nil.
//
// It is called before the client has its answer, and gives the system a moment
// for the first one: curl can be gone 2 ms after that, and its name with it.
func (p *programs) of(client *proxy.ClientConn) *store.Sender {
	sender, _ := p.byConn.Load(client.Id)
	found, _ := sender.(*store.Sender)
	found.WaitFor(process.Patience)
	return found
}

// at is of for places that know only the address of the client. It must still be
// connected.
func (p *programs) at(address string) *store.Sender {
	sender, _ := p.byAddress.Load(address)
	found, _ := sender.(*store.Sender)
	return found
}

// behind says what is behind a connection of this program.
func behind(found process.Program) store.Process {
	name := strings.TrimSuffix(strings.ToLower(found.Name), ".exe")
	if name == "adb" { // it only passes on what a phone sends, see package android
		return store.Process{Name: store.ProcessPhone}
	}
	return store.Process{Name: found.Name, PID: found.PID}
}
