// tgproxy: a minimal HTTPS (CONNECT) proxy for the SCADA Telegram bot when the server can't reach
// api.telegram.org itself. Runs on a PC that can. Only CONNECT to the allowed host:443, only from the
// allowed client addresses; TLS stays end-to-end between the bot and Telegram (the proxy sees no content).
//
//	tgproxy -listen :3129 -allow 193.106.171.128 -host api.telegram.org -out-iface "Ethernet 3"
//
// -out-iface: leave through this network adapter (its IPv4 is looked up on every connection — DHCP may change it),
// for a PC with two networks where only one of them reaches Telegram. Either an adapter name or the start of its
// IPv4 address ("192.168.126.") — the latter survives adapters being renamed / re-created.
package main

import (
	"bufio"
	"flag"
	"io"
	"log"
	"net"
	"net/http"
	"os"
	"strings"
	"time"
)

func main() {
	listen := flag.String("listen", ":3129", "address to listen on")
	allow := flag.String("allow", "193.106.171.128,127.0.0.1", "client IPs allowed to connect (comma separated)")
	host := flag.String("host", "api.telegram.org", "the only destination host (port 443)")
	logFile := flag.String("log", "", "log file (default: stderr)")
	outIface := flag.String("out-iface", "", "network adapter to reach the destination through (e.g. \"Ethernet 3\")")
	relayURL := flag.String("relay", "", "relay mode: connect OUT to this SCADA server (e.g. https://scada.tsst.su) instead of listening")
	keyFile := flag.String("key-file", "", "relay mode: file with the relay key (SCADA: GET /api/telegram/relay-key)")
	flag.Parse()
	if *logFile != "" {
		if f, err := os.OpenFile(*logFile, os.O_CREATE|os.O_APPEND|os.O_WRONLY, 0o644); err == nil {
			log.SetOutput(f)
		}
	}
	if *relayURL != "" {
		k, err := os.ReadFile(*keyFile)
		if err != nil {
			log.Fatal(err)
		}
		runRelay(strings.TrimRight(*relayURL, "/"), strings.TrimSpace(string(k)), *host, *outIface)
		return
	}
	clients := map[string]bool{}
	for _, a := range strings.Split(*allow, ",") {
		if a = strings.TrimSpace(a); a != "" {
			clients[a] = true
		}
	}
	target := *host + ":443"
	ln, err := net.Listen("tcp", *listen)
	if err != nil {
		log.Fatal(err)
	}
	log.Printf("tgproxy: %s -> %s, clients %s", *listen, target, *allow)
	for {
		c, err := ln.Accept()
		if err != nil {
			log.Print(err)
			time.Sleep(time.Second)
			continue
		}
		go serve(c, clients, target, *outIface)
	}
}

// dialer through the given adapter (its current IPv4 as the source address)
func dialer(iface string) (*net.Dialer, error) {
	d := &net.Dialer{Timeout: 10 * time.Second}
	if iface == "" {
		return d, nil
	}
	var addrs []net.Addr
	if ifc, err := net.InterfaceByName(iface); err == nil {
		if addrs, err = ifc.Addrs(); err != nil {
			return nil, err
		}
	} else if strings.Trim(iface, "0123456789.") == "" { // an address prefix: any adapter with such an IPv4
		if addrs, err = net.InterfaceAddrs(); err != nil {
			return nil, err
		}
	} else {
		return nil, err
	}
	for _, a := range addrs {
		if n, ok := a.(*net.IPNet); ok && n.IP.To4() != nil && (strings.HasPrefix(n.IP.String(), iface) || !strings.Contains(iface, ".")) {
			d.LocalAddr = &net.TCPAddr{IP: n.IP}
			return d, nil
		}
	}
	return nil, &net.AddrError{Err: "no IPv4 on the adapter", Addr: iface}
}

func serve(c net.Conn, clients map[string]bool, target, outIface string) {
	defer c.Close()
	ip, _, _ := net.SplitHostPort(c.RemoteAddr().String())
	if !clients[ip] {
		log.Printf("denied client %s", ip)
		return
	}
	_ = c.SetDeadline(time.Now().Add(15 * time.Second))
	br := bufio.NewReader(c)
	req, err := http.ReadRequest(br)
	if err != nil {
		return
	}
	if req.Method != http.MethodConnect || !strings.EqualFold(req.Host, target) {
		log.Printf("denied %s %s from %s", req.Method, req.Host, ip)
		_, _ = io.WriteString(c, "HTTP/1.1 403 Forbidden\r\nContent-Length: 0\r\n\r\n")
		return
	}
	d, err := dialer(outIface)
	var up net.Conn
	if err == nil {
		up, err = d.Dial("tcp", target)
	}
	if err != nil {
		log.Printf("dial %s: %v", target, err)
		_, _ = io.WriteString(c, "HTTP/1.1 502 Bad Gateway\r\nContent-Length: 0\r\n\r\n")
		return
	}
	defer up.Close()
	_ = c.SetDeadline(time.Time{})
	if _, err := io.WriteString(c, "HTTP/1.1 200 Connection Established\r\n\r\n"); err != nil {
		return
	}
	done := make(chan struct{}, 2)
	go func() { _, _ = io.Copy(up, br); done <- struct{}{} }() // br: bytes already buffered after the CONNECT line
	go func() { _, _ = io.Copy(c, up); done <- struct{}{} }()
	<-done
}
