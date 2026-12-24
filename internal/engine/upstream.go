package engine

import (
	"bufio"
	"cmp"
	"context"
	"crypto/rand"
	"crypto/tls"
	"encoding/base64"
	"errors"
	"fmt"
	"io"
	"net"
	"net/http"
	"net/netip"
	"net/url"
	"strconv"
	"strings"
	"time"

	"github.com/sirupsen/logrus"

	"github.com/Prateeks16/trafficmcp/internal/loopback"
)

// dialTimeout covers everything that it takes to reach a server.
const dialTimeout = 30 * time.Second

// upstream makes the connections to servers. It goes through another proxy if
// there is one, such as the proxy of a company, which often is the only way out
// to the internet. The zero value connects directly.
//
// go-mitmproxy can use such a proxy by itself. But it sends a password with
// special characters wrongly ("p%40ss" instead of "p@ss"), and its errors do not
// name the proxy. So it gets the address of a small proxy of our own, the relay,
// on a loopback port. ServeHTTP is that relay. Only plain HTTP takes another
// way, see upstreamTransport.
type upstream struct {
	proxy    *url.URL // has the password, so never print it; nil without a proxy
	bypass   []string // hosts to connect to directly, as in matchHost
	insecure bool     // do not check the certificate of an https proxy, for tests

	relay  *url.URL // where the relay listens
	server *http.Server
}

// ParseUpstream reads the address of an upstream proxy. Its errors never repeat
// the text, since that can have a password in it.
func ParseUpstream(text string) (*url.URL, error) {
	const form = "write it as http://user:password@host:port, with special characters in the password as in a URL, such as %40 for @"
	if !strings.Contains(text, "://") {
		text = "http://" + text
	}
	address, err := url.Parse(text)
	// A "/", "?" or "#" in a password ends the host too early. What url.Parse
	// takes for the host is then a part of the password.
	if err != nil || address.Hostname() == "" || strings.Trim(address.Path, "/") != "" || address.RawQuery != "" || address.Fragment != "" {
		return nil, errors.New("this is not the address of a proxy: " + form)
	}
	if address.Scheme != "http" && address.Scheme != "https" {
		return nil, errors.New("only http and https proxies work: " + form)
	}
	return address, nil
}

// PointsTo reports whether proxy is the one that listens at address. With itself
// as its upstream proxy, trafficmcp would call itself without end.
func PointsTo(proxy *url.URL, address net.Addr) bool {
	own, ok := address.(*net.TCPAddr)
	if !ok || proxyPort(proxy) != strconv.Itoa(own.Port) {
		return false
	}
	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer cancel()
	// A name that cannot be found is a problem for later, and not this one.
	found, _ := net.DefaultResolver.LookupNetIP(ctx, "ip", proxy.Hostname())
	for _, ip := range found {
		ip = ip.Unmap() // Go also writes IPv4 addresses in the form of IPv6
		if ip == own.AddrPort().Addr().Unmap() || ip.IsUnspecified() {
			return true
		}
	}
	return false
}

func proxyPort(proxy *url.URL) string {
	return cmp.Or(proxy.Port(), map[string]string{"http": "80", "https": "443"}[proxy.Scheme])
}

// startRelay opens the port of the relay. The random password keeps other
// programs on this machine out.
func (u *upstream) startRelay() error {
	listener, err := loopback.Listen("127.0.0.1:0")
	if err != nil {
		return err
	}
	u.relay = &url.URL{Scheme: "http", User: url.UserPassword("trafficmcp", rand.Text()), Host: listener.Addr().String()}
	u.server = &http.Server{Handler: u, ReadHeaderTimeout: 5 * time.Second}
	go u.server.Serve(listener)
	return nil
}

func (u *upstream) close() {
	if u.server != nil {
		u.server.Close()
	}
}

// name is how messages call the proxy. It leaves out the user and password.
func (u *upstream) name() string {
	return u.proxy.Scheme + "://" + u.proxy.Host
}

// uses reports whether connections to a host, with or without a port, go through
// the upstream proxy. No other machine can reach our localhost, so that never does.
// Other names of this computer are not known here; they need a bypass.
func (u *upstream) uses(authority string) bool {
	if u.proxy == nil {
		return false
	}
	host := hostName(authority)
	if isLocalhost(host) {
		return false
	}
	for _, pattern := range u.bypass {
		if matchHost(host, pattern) {
			return false
		}
	}
	return true
}

// isLocalhost knows more forms than loopback.IsLoopback, which decides what may
// listen. Connecting to 0.0.0.0 or [::] also leads to this computer, and so does
// every name that ends in .localhost (RFC 6761).
func isLocalhost(host string) bool {
	if loopback.IsLoopback(host) || strings.HasSuffix(host, ".localhost") {
		return true
	}
	ip, err := netip.ParseAddr(host)
	return err == nil && (ip.Unmap().IsLoopback() || ip.Unmap().IsUnspecified())
}

// dial connects to a server. address needs a port.
func (u *upstream) dial(ctx context.Context, address string) (net.Conn, error) {
	ctx, cancel := context.WithTimeout(ctx, dialTimeout)
	defer cancel()
	if !u.uses(address) {
		return new(net.Dialer).DialContext(ctx, "tcp", address)
	}
	conn, err := new(net.Dialer).DialContext(ctx, "tcp", net.JoinHostPort(u.proxy.Hostname(), proxyPort(u.proxy)))
	if err != nil {
		return nil, u.unreachable(err)
	}
	// Reading and writing know nothing about ctx. Closing the connection stops them.
	stop := context.AfterFunc(ctx, func() { conn.Close() })
	tunnel, err := u.connect(ctx, conn, address)
	if !stop() {
		err = u.unreachable(ctx.Err())
	}
	if err != nil {
		conn.Close()
		return nil, err
	}
	return tunnel, nil
}

// connect asks the proxy, on a new connection to it, for a tunnel to address.
func (u *upstream) connect(ctx context.Context, conn net.Conn, address string) (net.Conn, error) {
	if u.proxy.Scheme == "https" {
		secure := tls.Client(conn, &tls.Config{ServerName: u.proxy.Hostname(), InsecureSkipVerify: u.insecure})
		if err := secure.HandshakeContext(ctx); err != nil {
			return nil, u.unreachable(err)
		}
		conn = secure
	}
	request := &http.Request{Method: http.MethodConnect, URL: &url.URL{Opaque: address}, Host: address, Header: http.Header{}}
	if login := u.proxy.User; login != nil {
		request.Header.Set("Proxy-Authorization", basicLogin(login))
	}
	if err := request.Write(conn); err != nil {
		return nil, u.unreachable(err)
	}
	reader := bufio.NewReader(conn)
	response, err := http.ReadResponse(reader, request)
	if err != nil {
		return nil, u.unreachable(err)
	}
	if err := u.checkAnswer(address, response.StatusCode); err != nil {
		return nil, err
	}
	return &tunnelConn{Conn: conn, reader: reader}, nil
}

// checkAnswer looks at what the proxy says to CONNECT.
func (u *upstream) checkAnswer(address string, status int) error {
	if status == http.StatusProxyAuthRequired {
		return u.refused()
	}
	if status/100 != 2 {
		return fmt.Errorf("the upstream proxy %s refused to connect to %s: %d %s",
			u.name(), address, status, http.StatusText(status))
	}
	return nil
}

func basicLogin(login *url.Userinfo) string {
	password, _ := login.Password()
	return "Basic " + base64.StdEncoding.EncodeToString([]byte(login.Username()+":"+password))
}

func (u *upstream) unreachable(err error) error {
	return fmt.Errorf("cannot connect through the upstream proxy %s: %w", u.name(), err)
}

func (u *upstream) refused() error {
	return fmt.Errorf("the upstream proxy %s refused the login (407 Proxy Authentication Required); check its user and password in -upstream", u.name())
}

// tunnelConn reads what came together with the answer of the proxy first.
type tunnelConn struct {
	net.Conn
	reader *bufio.Reader
}

func (c *tunnelConn) Read(p []byte) (int, error) { return c.reader.Read(p) }

func (c *tunnelConn) CloseWrite() error { return closeWrite(c.Conn) }

// closeWrite tells the other side that no more data will come, and still lets it
// send. Not every kind of connection can do that. Then nothing happens, because
// closing it would cut off what the other side still sends.
func closeWrite(conn net.Conn) error {
	if half, ok := conn.(interface{ CloseWrite() error }); ok {
		return half.CloseWrite()
	}
	return nil
}

// ServeHTTP is the relay: go-mitmproxy asks it for a tunnel to a server.
func (u *upstream) ServeHTTP(w http.ResponseWriter, r *http.Request) {
	if r.Method != http.MethodConnect || r.Header.Get("Proxy-Authorization") != basicLogin(u.relay.User) {
		http.Error(w, "this port is for trafficmcp only", http.StatusForbidden)
		return
	}
	server, dialErr := u.dial(r.Context(), r.Host)
	if dialErr == nil {
		defer server.Close()
	} else {
		logrus.Error(dialErr)
	}
	client, buffered, err := http.NewResponseController(w).Hijack()
	if err != nil {
		return
	}
	defer client.Close()
	if dialErr != nil {
		// go-mitmproxy makes an error of the text after the status code. It
		// ends up in the store as the reason of the failure.
		text := strings.Join(strings.Fields(dialErr.Error()), " ")
		fmt.Fprintf(client, "HTTP/1.1 502 %s\r\n\r\n", text)
		return
	}
	if _, err := io.WriteString(client, "HTTP/1.1 200 OK\r\n\r\n"); err == nil {
		pipe(client, buffered.Reader, server)
	}
}

// pipe copies bytes both ways until the server is done, and closes both sides.
// It returns how many went up to the server and down to the client.
func pipe(client net.Conn, fromClient io.Reader, server net.Conn) (up, down int64) {
	uploaded := make(chan int64, 1)
	go func() {
		n, _ := io.Copy(server, fromClient)
		closeWrite(server)
		uploaded <- n
	}()
	down, _ = io.Copy(client, server)
	client.Close() // also unblocks the upload if the server closed first
	server.Close()
	return <-uploaded, down
}

// upstreamTransport carries plain HTTP. Such a request does not need a tunnel:
// Go sends it to the upstream proxy itself, and keeps the connection for the
// next one. What is left to do here is to tell the errors of the proxy from the
// answers of the server.
type upstreamTransport struct {
	*http.Transport
	upstream *upstream
}

func newUpstreamTransport(transport *http.Transport, u *upstream) *upstreamTransport {
	transport.Proxy = func(r *http.Request) (*url.URL, error) {
		if u.uses(r.URL.Host) {
			return u.proxy, nil
		}
		return nil, nil
	}
	transport.ForceAttemptHTTP2 = false // Go would also speak it to an https proxy
	// A few clients send even https:// without a tunnel. Then Go asks for one.
	transport.OnProxyConnectResponse = func(_ context.Context, _ *url.URL, request *http.Request, response *http.Response) error {
		return u.checkAnswer(request.Host, response.StatusCode)
	}
	return &upstreamTransport{Transport: transport, upstream: u}
}

func (t *upstreamTransport) RoundTrip(r *http.Request) (*http.Response, error) {
	response, err := t.Transport.RoundTrip(r)
	if !t.upstream.uses(r.URL.Host) {
		return response, err
	}
	var failed *net.OpError
	if errors.As(err, &failed) && failed.Op == "proxyconnect" {
		return nil, t.upstream.unreachable(failed.Err)
	}
	if err == nil && response.StatusCode == http.StatusProxyAuthRequired {
		response.Body.Close()
		return nil, t.upstream.refused()
	}
	return response, err
}
