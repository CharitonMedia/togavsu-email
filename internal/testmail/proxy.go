package testmail

import (
	"bufio"
	"io"
	"net"
	"net/http"
	"sync"
)

// Proxy stands in for the core's module proxy (http://core:3128) in tests: it answers
// HTTP CONNECT on 127.0.0.1, records each target, tunnels to targets on 127.0.0.1 and
// refuses every other target with 403, as the core refuses an unapproved destination.
// Point HTTPS_PROXY at URL (t.Setenv) so modulekit.DialProxy and the module's HTTP
// client use it.
type Proxy struct {
	URL string

	ln      net.Listener
	mu      sync.Mutex
	targets []string
	conns   map[net.Conn]bool
}

// NewProxy starts a proxy on 127.0.0.1.
func NewProxy() *Proxy {
	ln, err := net.Listen("tcp", Loopback+":0")
	if err != nil {
		panic(err)
	}
	p := &Proxy{URL: "http://" + ln.Addr().String(), ln: ln, conns: map[net.Conn]bool{}}
	go p.serve()
	return p
}

// Targets returns the host:port of every CONNECT the proxy received, refused ones too.
func (p *Proxy) Targets() []string {
	p.mu.Lock()
	defer p.mu.Unlock()
	return append([]string(nil), p.targets...)
}

// Close stops the listener and every open tunnel.
func (p *Proxy) Close() {
	p.ln.Close()
	p.mu.Lock()
	defer p.mu.Unlock()
	for c := range p.conns {
		c.Close()
	}
}

func (p *Proxy) track(c net.Conn, open bool) {
	p.mu.Lock()
	defer p.mu.Unlock()
	if open {
		p.conns[c] = true
	} else {
		delete(p.conns, c)
	}
}

func (p *Proxy) serve() {
	for {
		c, err := p.ln.Accept()
		if err != nil {
			return
		}
		go p.tunnel(c)
	}
}

func (p *Proxy) tunnel(c net.Conn) {
	p.track(c, true)
	defer p.track(c, false)
	defer c.Close()
	br := bufio.NewReader(c)
	req, err := http.ReadRequest(br)
	if err != nil {
		return
	}
	if req.Method != http.MethodConnect {
		io.WriteString(c, "HTTP/1.1 405 Method Not Allowed\r\nContent-Length: 0\r\n\r\n")
		return
	}
	p.mu.Lock()
	p.targets = append(p.targets, req.Host)
	p.mu.Unlock()
	host, _, err := net.SplitHostPort(req.Host)
	if err != nil || host != Loopback {
		io.WriteString(c, "HTTP/1.1 403 Forbidden\r\nContent-Length: 0\r\n\r\n")
		return
	}
	up, err := net.Dial("tcp", req.Host)
	if err != nil {
		io.WriteString(c, "HTTP/1.1 502 Bad Gateway\r\nContent-Length: 0\r\n\r\n")
		return
	}
	p.track(up, true)
	defer p.track(up, false)
	defer up.Close()
	if _, err := io.WriteString(c, "HTTP/1.1 200 Connection established\r\n\r\n"); err != nil {
		return
	}
	done := make(chan struct{})
	go func() {
		io.Copy(up, br)
		up.Close()
		close(done)
	}()
	io.Copy(c, up)
	c.Close()
	<-done
}
