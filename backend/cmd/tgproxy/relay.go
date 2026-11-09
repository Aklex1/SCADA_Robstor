package main

// Relay mode (-relay https://scada.tsst.su -key-file key.txt): for networks where the SCADA server can't connect to
// this PC. Workers long-poll the server for the bot's requests to api.telegram.org, perform them from this PC and
// post the responses back. Only https://<host>/… requests are performed.

import (
	"bytes"
	"crypto/tls"
	"encoding/json"
	"io"
	"log"
	"net/http"
	"net/url"
	"sync/atomic"
	"time"
)

type relayJob struct {
	ID          string `json:"id"`
	Method      string `json:"method"`
	URL         string `json:"url"`
	ContentType string `json:"content_type"`
	Body        []byte `json:"body"`
}

type relayResult struct {
	ID          string `json:"id"`
	Status      int    `json:"status"`
	ContentType string `json:"content_type"`
	Body        []byte `json:"body"`
	Error       string `json:"error"`
}

func runRelay(server, key, host, outIface string) {
	// the SCADA server: directly (never the PC's system proxy / VPN)
	toServer := &http.Client{Timeout: 45 * time.Second, Transport: &http.Transport{Proxy: nil, TLSClientConfig: &tls.Config{MinVersion: tls.VersionTLS12}}}
	toTelegram := func() *http.Client { // one client (keep-alive to Telegram) for all workers
		tr := &http.Transport{Proxy: nil, TLSClientConfig: &tls.Config{MinVersion: tls.VersionTLS12}, ForceAttemptHTTP2: true}
		if d, err := dialer(outIface); err == nil {
			tr.DialContext = d.DialContext
		} else {
			log.Printf("out-iface %q: %v", outIface, err)
		}
		return &http.Client{Timeout: 75 * time.Second, Transport: tr}
	}
	tg := toTelegram()
	log.Printf("tgproxy relay: %s <- bot requests -> %s", server, host)
	var ok atomic.Bool
	for w := 0; w < 4; w++ {
		go func() {
			for {
				req, _ := http.NewRequest("GET", server+"/api/tgrelay/next", nil)
				req.Header.Set("X-Relay-Key", key)
				resp, err := toServer.Do(req)
				if err != nil || resp.StatusCode >= 300 && resp.StatusCode != 204 {
					if ok.Swap(false) || err != nil && w == 0 {
						log.Printf("relay: server %v %v", err, status(resp))
					}
					if resp != nil {
						resp.Body.Close()
					}
					time.Sleep(5 * time.Second)
					continue
				}
				if !ok.Swap(true) {
					log.Printf("relay: connected to %s", server)
				}
				if resp.StatusCode == 204 {
					resp.Body.Close()
					continue
				}
				var j relayJob
				err = json.NewDecoder(resp.Body).Decode(&j)
				resp.Body.Close()
				if err != nil {
					continue
				}
				res := perform(tg, host, j)
				body, _ := json.Marshal(res)
				pr, _ := http.NewRequest("POST", server+"/api/tgrelay/result", bytes.NewReader(body))
				pr.Header.Set("X-Relay-Key", key)
				pr.Header.Set("Content-Type", "application/json")
				if r, err := toServer.Do(pr); err == nil {
					r.Body.Close()
				} else {
					log.Printf("relay: result %v", err)
				}
			}
		}()
	}
	select {}
}

func status(r *http.Response) string {
	if r == nil {
		return ""
	}
	return r.Status
}

func perform(cl *http.Client, host string, j relayJob) relayResult {
	res := relayResult{ID: j.ID}
	u, err := url.Parse(j.URL)
	if err != nil || u.Scheme != "https" || u.Host != host {
		res.Error = "запрещённый адрес"
		return res
	}
	req, err := http.NewRequest(j.Method, j.URL, bytes.NewReader(j.Body))
	if err != nil {
		res.Error = err.Error()
		return res
	}
	if j.ContentType != "" {
		req.Header.Set("Content-Type", j.ContentType)
	}
	resp, err := cl.Do(req)
	if err != nil {
		// the URL carries the bot token: never return / log it
		res.Error = "запрос к Telegram не выполнен"
		if ue, ok := err.(*url.Error); ok {
			res.Error += ": " + ue.Err.Error()
		}
		return res
	}
	defer resp.Body.Close()
	res.Status, res.ContentType = resp.StatusCode, resp.Header.Get("Content-Type")
	res.Body, err = io.ReadAll(io.LimitReader(resp.Body, 20<<20))
	if err != nil {
		res.Error = err.Error()
	}
	return res
}
