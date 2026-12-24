package main

import (
	"crypto/subtle"
	_ "embed"
	"encoding/base64"
	"encoding/json"
	"fmt"
	"io"
	"net"
	"net/http"
	"strings"

	"github.com/pion/ice/v4"
	"github.com/pion/webrtc/v4"
	qrcode "github.com/skip2/go-qrcode"
)

//go:embed web/index.html
var phonePage string

//go:embed web/pc.html
var pcPage string

func newServer(o options, pin string, mod *modLink) (*server, error) {
	var se webrtc.SettingEngine
	se.SetNetworkTypes([]webrtc.NetworkType{webrtc.NetworkTypeUDP4})
	se.SetIncludeLoopbackCandidate(true)
	// a phone hides its address behind an mDNS name; it finds us by ours, so the name need not be looked up
	se.SetICEMulticastDNSMode(ice.MulticastDNSModeDisabled)
	return &server{opt: o, pin: pin, key: randomDigits(1_000_000_000_000_000, 15), mod: mod,
		api: webrtc.NewAPI(webrtc.WithSettingEngine(se))}, nil
}

// onPC lets in this PC's own browser alone, with the key it was opened with: the start page runs programs.
func (s *server) onPC(next http.HandlerFunc) http.HandlerFunc {
	return func(w http.ResponseWriter, r *http.Request) {
		ip, _, _ := net.SplitHostPort(r.RemoteAddr)
		key := r.URL.Query().Get("key")
		if !net.ParseIP(ip).IsLoopback() || !strings.HasPrefix(r.Host, "127.0.0.1:") ||
			subtle.ConstantTimeCompare([]byte(key), []byte(s.key)) != 1 {
			http.NotFound(w, r)
			return
		}
		next(w, r)
	}
}

func reply(w http.ResponseWriter, v any) {
	w.Header().Set("Content-Type", "application/json")
	w.Header().Set("Cache-Control", "no-store")
	json.NewEncoder(w).Encode(v)
}

func html(w http.ResponseWriter, page string) {
	w.Header().Set("Content-Type", "text/html; charset=utf-8")
	w.Header().Set("Cache-Control", "no-store")
	w.Header().Set("Referrer-Policy", "no-referrer")
	w.Header().Set("X-Frame-Options", "DENY")
	io.WriteString(w, page)
}

type address struct {
	URL string `json:"url"`
	QR  string `json:"qr"`
}

func (s *server) info(w http.ResponseWriter, r *http.Request) {
	var addrs []address
	for _, ip := range lanAddrs() {
		u := fmt.Sprintf("http://%s:%d/", ip, s.port)
		png, err := qrcode.Encode(u+"#"+s.pin, qrcode.Medium, 640)
		if err == nil {
			addrs = append(addrs, address{u, "data:image/png;base64," + base64.StdEncoding.EncodeToString(png)})
		}
	}
	reply(w, map[string]any{"pin": s.pin, "addrs": addrs, "saves": s.run.saves(), "problem": s.run.check(s.opt.dir)})
}

func (s *server) status(w http.ResponseWriter, r *http.Request) {
	pc, hasPC := s.mod.flags(rolePC)
	ph, hasPhone := s.mod.flags(rolePhone)
	s.mu.Lock()
	phone := s.player != nil && s.player.pc.ConnectionState() == webrtc.PeerConnectionStateConnected
	s.mu.Unlock()
	step, problem := s.run.state()
	reply(w, map[string]any{"phone": phone, "step": step, "problem": problem, "pc": hasPC, "pcPlays": pc&playing != 0,
		"copy": hasPhone, "copyPlays": ph&playing != 0})
}

func (s *server) start(w http.ResponseWriter, r *http.Request) {
	var in struct{ Slot int }
	if json.NewDecoder(http.MaxBytesReader(w, r.Body, 1024)).Decode(&in) != nil || in.Slot < -1 || in.Slot == 0 || in.Slot > 8 {
		http.Error(w, "slot", http.StatusBadRequest)
		return
	}
	if err := s.run.start(s.opt, in.Slot, s.mod); err != nil {
		reply(w, map[string]string{"problem": err.Error()})
		return
	}
	reply(w, map[string]string{})
}

func (s *server) handler() http.Handler {
	page := strings.Replace(phonePage, "window.SERVER=false/*SERVER*/", "window.SERVER=true", 1)
	mux := http.NewServeMux()
	mux.HandleFunc("GET /{$}", func(w http.ResponseWriter, r *http.Request) { html(w, page) })
	mux.HandleFunc("POST /offer", s.offer)
	mux.HandleFunc("GET /pc", s.onPC(func(w http.ResponseWriter, r *http.Request) { html(w, pcPage) }))
	mux.HandleFunc("GET /pc/info", s.onPC(s.info))
	mux.HandleFunc("GET /pc/status", s.onPC(s.status))
	mux.HandleFunc("POST /pc/start", s.onPC(s.start))
	return mux
}
