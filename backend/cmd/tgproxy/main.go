// tgproxy: a minimal HTTPS (CONNECT) proxy for the SCADA Telegram bot when the server can't reach
// api.telegram.org itself. Runs on a PC that can. Only CONNECT to the allowed host:443, only from the
// allowed client addresses; TLS stays end-to-end between the bot and Telegram (the proxy sees no content).
//
//	tgproxy -listen :3129 -allow 193.106.171.128 -host api.telegram.org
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
	flag.Parse()
	if *logFile != "" {
		if f, err := os.OpenFile(*logFile, os.O_CREATE|os.O_APPEND|os.O_WRONLY, 0o644); err == nil {
			log.SetOutput(f)
		}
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
		go serve(c, clients, target)
	}
}

func serve(c net.Conn, clients map[string]bool, target string) {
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
	up, err := net.DialTimeout("tcp", target, 10*time.Second)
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
