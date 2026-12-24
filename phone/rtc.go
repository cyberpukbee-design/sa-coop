package main

import (
	"crypto/subtle"
	"encoding/binary"
	"encoding/json"
	"errors"
	"io"
	"log"
	"net"
	"net/http"
	"os"
	"os/exec"
	"sync"
	"time"

	"github.com/pion/webrtc/v4"
)

const (
	inputSize = 24 // what the phone sends, see send() in index.html
	silence   = 500 * time.Millisecond
	maxFails  = 5
	lockout   = time.Minute
)

type options struct {
	addr, source, encoder, ffmpeg, dir string
	width, height, fps, kbps, modPort  int
}

type server struct {
	opt  options
	pin  string
	key  string
	port int
	api  *webrtc.API
	mod  *modLink
	run  runner

	mu     sync.Mutex
	player *player // one phone at a time: a new one takes over
	fails  int
	until  time.Time
}

type player struct {
	pc   *webrtc.PeerConnection
	stop chan struct{}
	once sync.Once
}

func (p *player) close() {
	p.once.Do(func() { close(p.stop); go p.pc.Close() })
}

// checkPin answers 0 when the code is right, else the HTTP status.
func (s *server) checkPin(pin string) int {
	s.mu.Lock()
	defer s.mu.Unlock()
	if time.Now().Before(s.until) {
		return http.StatusTooManyRequests
	}
	if subtle.ConstantTimeCompare([]byte(pin), []byte(s.pin)) == 1 {
		s.fails = 0
		return 0
	}
	if s.fails++; s.fails >= maxFails {
		s.fails, s.until = 0, time.Now().Add(lockout)
	}
	return http.StatusForbidden
}

func (s *server) offer(w http.ResponseWriter, r *http.Request) {
	var in struct{ Pin, SDP string }
	if json.NewDecoder(http.MaxBytesReader(w, r.Body, 64<<10)).Decode(&in) != nil {
		http.Error(w, "bad request", http.StatusBadRequest)
		return
	}
	if code := s.checkPin(in.Pin); code != 0 {
		http.Error(w, "pin", code)
		return
	}
	sdp, err := s.connect(in.SDP)
	if err != nil {
		log.Print("Телефон не подключился: ", err)
		http.Error(w, "webrtc", http.StatusInternalServerError)
		return
	}
	io.WriteString(w, sdp)
}

func (s *server) connect(sdp string) (string, error) {
	pc, err := s.api.NewPeerConnection(webrtc.Configuration{})
	if err != nil {
		return "", err
	}
	p := &player{pc: pc, stop: make(chan struct{})}
	track, err := webrtc.NewTrackLocalStaticRTP(webrtc.RTPCodecCapability{MimeType: webrtc.MimeTypeH264, ClockRate: 90000,
		SDPFmtpLine: "level-asymmetry-allowed=1;packetization-mode=1;profile-level-id=42e01f"}, "video", "game")
	if err == nil {
		var sender *webrtc.RTPSender
		if sender, err = pc.AddTrack(track); err == nil {
			go func() { // reading keeps the resending of lost packets going
				b := make([]byte, 1500)
				for {
					if _, _, e := sender.Read(b); e != nil {
						return
					}
				}
			}()
		}
	}
	if err != nil {
		pc.Close()
		return "", err
	}
	var start sync.Once
	pc.OnConnectionStateChange(func(st webrtc.PeerConnectionState) {
		switch st {
		case webrtc.PeerConnectionStateConnected:
			start.Do(func() { log.Print("Телефон подключился"); go s.video(p, track) })
		case webrtc.PeerConnectionStateFailed, webrtc.PeerConnectionStateClosed:
			p.close()
		}
	})
	pc.OnDataChannel(func(dc *webrtc.DataChannel) {
		if dc.Label() == "input" {
			s.input(p, dc)
		}
	})
	done := webrtc.GatheringCompletePromise(pc)
	if err = pc.SetRemoteDescription(webrtc.SessionDescription{Type: webrtc.SDPTypeOffer, SDP: sdp}); err == nil {
		var ans webrtc.SessionDescription
		if ans, err = pc.CreateAnswer(nil); err == nil {
			err = pc.SetLocalDescription(ans)
		}
	}
	if err != nil {
		p.close()
		return "", err
	}
	select {
	case <-done:
	case <-time.After(2 * time.Second):
	}
	s.mu.Lock()
	old := s.player
	s.player = p
	s.mu.Unlock()
	if old != nil {
		old.close()
	}
	time.AfterFunc(15*time.Second, func() { // an offer that never became a connection
		if st := pc.ConnectionState(); st == webrtc.PeerConnectionStateNew || st == webrtc.PeerConnectionStateConnecting {
			p.close()
		}
	})
	return pc.LocalDescription().SDP, nil
}

// video runs ffmpeg while the phone is connected and passes its RTP on.
func (s *server) video(p *player, track *webrtc.TrackLocalStaticRTP) {
	l, err := net.ListenUDP("udp4", &net.UDPAddr{IP: net.IPv4(127, 0, 0, 1)})
	if err != nil {
		log.Print(err)
		return
	}
	l.SetReadBuffer(4 << 20)
	go func() { <-p.stop; l.Close() }()
	go func() {
		b := make([]byte, 2048)
		for {
			n, _, err := l.ReadFromUDP(b)
			if errors.Is(err, net.ErrClosed) {
				return
			}
			if err == nil {
				track.Write(b[:n])
			}
		}
	}()
	s.mod.want(s.opt.fps)
	defer s.mod.want(0)
	cmd := exec.Command(s.opt.ffmpeg, ffmpegArgs(s.opt, l.LocalAddr().(*net.UDPAddr).Port)...)
	hideWindow(cmd)
	cmd.Stderr = os.Stderr
	in, err := cmd.StdinPipe()
	if err == nil {
		err = cmd.Start()
	}
	if err != nil {
		log.Print("Не запустился ffmpeg: ", err)
		p.close()
		return
	}
	s.mod.feed(in, p.stop, s.opt)
	cmd.Process.Kill()
	cmd.Wait()
	p.close() // the phone connects again by itself if ffmpeg was what ended
}

// newer tells whether sequence number a comes after b, across the wrap.
func newer(a, b uint32) bool { return int32(a-b) > 0 }

// input passes the phone's state to the mod: "SAP1" and the phone's 24 bytes. When the phone goes silent the last state
// is sent once more with every button and stick let go, or the player would run on by themselves.
func (s *server) input(p *player, dc *webrtc.DataChannel) {
	in := make(chan []byte, 64)
	dc.OnMessage(func(m webrtc.DataChannelMessage) {
		if len(m.Data) == inputSize {
			select {
			case in <- m.Data:
			default:
			}
		}
	})
	closed := make(chan struct{})
	var once sync.Once
	dc.OnClose(func() { once.Do(func() { close(closed) }) })
	go s.state(p, dc)
	go func() {
		pkt := append([]byte("SAP1"), make([]byte, inputSize)...)
		var last uint32
		held := false
		release := func() {
			if held {
				last++
				binary.LittleEndian.PutUint32(pkt[4:], last)
				clear(pkt[8:20])
				s.mod.input(pkt)
				held = false
			}
		}
		t := time.NewTimer(silence)
		defer t.Stop()
		for {
			select {
			case b := <-in:
				if seq := binary.LittleEndian.Uint32(b); newer(seq, last) {
					last = seq
					copy(pkt[4:], b)
					s.mod.input(pkt)
					held = true
				}
				t.Reset(silence)
			case <-t.C:
				release()
			case <-closed:
				release()
				return
			case <-p.stop:
				release()
				return
			}
		}
	}()
}

// state tells the page which buttons to show and what to say, see onState in index.html.
func (s *server) state(p *player, dc *webrtc.DataChannel) {
	t := time.NewTicker(150 * time.Millisecond)
	defer t.Stop()
	last, sent := byte(0xFF), 0
	for {
		select {
		case <-p.stop:
			return
		case <-t.C:
		}
		// the channel may lose a packet: the state is told again every second
		if f := s.mod.pageFlags(); f != last || sent%7 == 0 {
			if dc.ReadyState() == webrtc.DataChannelStateOpen && dc.Send([]byte{f}) == nil {
				last = f
			}
		}
		sent++
	}
}
