package main

import (
	"encoding/binary"
	"fmt"
	"io"
	"log"
	"net"
	"sync"
	"time"
)

// The other end is src/client/shared/lib/phone/Phone.cpp of the mod.
const (
	rolePC = iota
	rolePhone

	inVehicle = 1
	inMenu    = 2
	playing   = 4
	online    = 8

	// what the page gets
	pageVehicle = 1
	pageMenu    = 2
	pageWaiting = 4 // no picture of either copy yet
	pageWatches = 8 // the PC's picture: the phone's player is not in the world yet
)

type game struct {
	conn  net.Conn
	wmu   sync.Mutex
	flags uint32
	seen  bool // a frame has come
}

func (g *game) send(b []byte) {
	g.wmu.Lock()
	defer g.wmu.Unlock()
	g.conn.SetWriteDeadline(time.Now().Add(time.Second))
	g.conn.Write(b)
}

type modLink struct {
	mu    sync.Mutex
	games [2]*game
	fps   int
	frame []byte // the last one of the copy shown
	fresh chan struct{}
	size  int
}

func newModLink(port, width, height int) (*modLink, error) {
	l, err := net.Listen("tcp4", fmt.Sprintf("127.0.0.1:%d", port))
	if err != nil {
		return nil, err
	}
	m := &modLink{fresh: make(chan struct{}, 1), size: width * height * 4}
	go func() {
		for {
			c, err := l.Accept()
			if err != nil {
				return
			}
			go m.serve(c)
		}
	}()
	return m, nil
}

func (m *modLink) serve(c net.Conn) {
	defer c.Close()
	h := make([]byte, 16)
	if _, err := io.ReadFull(c, h); err != nil || string(h[:4]) != "SAH1" {
		return
	}
	role := binary.LittleEndian.Uint32(h[4:])
	if role > rolePhone {
		return
	}
	g := &game{conn: c}
	m.mu.Lock()
	if old := m.games[role]; old != nil {
		old.conn.Close()
	}
	m.games[role] = g
	m.mu.Unlock()
	m.ask()
	defer func() {
		m.mu.Lock()
		if m.games[role] == g {
			m.games[role] = nil
		}
		m.mu.Unlock()
		m.ask()
	}()
	buf := make([]byte, m.size)
	for {
		c.SetReadDeadline(time.Now().Add(5 * time.Minute)) // a long load sends nothing new, but the link stays
		if _, err := io.ReadFull(c, h); err != nil {
			return
		}
		flags := binary.LittleEndian.Uint32(h[4:])
		m.mu.Lock()
		changed := (g.flags^flags)&playing != 0
		g.flags = flags
		m.mu.Unlock()
		if changed {
			m.ask()
		}
		if string(h[:4]) != "SAV1" {
			continue
		}
		w, hh := binary.LittleEndian.Uint32(h[8:]), binary.LittleEndian.Uint32(h[12:])
		if w > 4096 || hh > 4096 || int(w*hh*4) != m.size {
			log.Printf("Мод прислал картинку %dx%d, а нужна другая", w, hh)
			return
		}
		if _, err := io.ReadFull(c, buf); err != nil {
			return
		}
		m.mu.Lock()
		g.seen = true
		if m.shown() == int(role) {
			m.frame, buf = buf, m.frame
			if len(buf) != m.size {
				buf = make([]byte, m.size)
			}
			select {
			case m.fresh <- struct{}{}:
			default:
			}
		}
		m.mu.Unlock()
	}
}

// shown is the copy the phone sees: its own, or the PC's until its own player is in the world. Called locked.
func (m *modLink) shown() int {
	phone, pc := m.games[rolePhone], m.games[rolePC]
	if phone != nil && phone.flags&playing != 0 {
		return rolePhone
	}
	if pc != nil {
		return rolePC
	}
	return rolePhone
}

// ask tells each copy how many frames a second are wanted of it: reading a frame back costs the game time.
func (m *modLink) ask() {
	m.mu.Lock()
	shown, games, fps := m.shown(), m.games, m.fps
	m.mu.Unlock()
	for role, g := range games {
		if g == nil {
			continue
		}
		b := make([]byte, 28)
		copy(b, "SAF1")
		if role == shown {
			binary.LittleEndian.PutUint32(b[4:], uint32(fps))
		}
		g.send(b)
	}
}

func (m *modLink) want(fps int) {
	m.mu.Lock()
	m.fps = fps
	m.mu.Unlock()
	m.ask()
}

func (m *modLink) input(pkt []byte) {
	m.mu.Lock()
	g := m.games[rolePhone]
	m.mu.Unlock()
	if g != nil {
		g.send(pkt)
	}
}

func (m *modLink) flags(role int) (f uint32, there bool) {
	m.mu.Lock()
	defer m.mu.Unlock()
	if g := m.games[role]; g != nil {
		return g.flags, true
	}
	return 0, false
}

func (m *modLink) pageFlags() (f byte) {
	m.mu.Lock()
	defer m.mu.Unlock()
	role := m.shown()
	g := m.games[role]
	if g == nil || !g.seen {
		return pageWaiting
	}
	if role == rolePC {
		return pageWatches
	}
	if g.flags&inVehicle != 0 {
		f |= pageVehicle
	}
	if g.flags&inMenu != 0 {
		f |= pageMenu
	}
	return f
}

// feed writes frames to ffmpeg until stop. Without a new one the last goes again, for a phone that has just joined.
func (m *modLink) feed(w io.WriteCloser, stop chan struct{}, o options) {
	defer w.Close()
	out := make([]byte, m.size)
	for i := range out {
		out[i] = 0x18
	}
	done := make(chan struct{})
	defer close(done)
	go func() { // a write stuck in ffmpeg ends with it
		select {
		case <-stop:
			w.Close()
		case <-done:
		}
	}()
	idle := time.NewTicker(100 * time.Millisecond)
	defer idle.Stop()
	for {
		m.mu.Lock()
		if len(m.frame) == m.size {
			copy(out, m.frame)
		}
		m.mu.Unlock()
		if _, err := w.Write(out); err != nil {
			return
		}
		idle.Reset(100 * time.Millisecond)
		select {
		case <-stop:
			return
		case <-m.fresh:
		case <-idle.C:
		}
	}
}
