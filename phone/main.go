// SA-PHONE plays GTA San Andreas for two on one PC: the second player holds a phone, and nothing is installed on it.
//
//	phone's browser  <- H.264 over WebRTC -  SA-PHONE  <- frames -  the game's second copy (coop.asi)
//	phone's browser  -     touches        ->  SA-PHONE  - input ->
//
// The co-op itself is SA:COOP's: the two copies meet through its server on this PC.
package main

import (
	"crypto/rand"
	"errors"
	"flag"
	"fmt"
	"log"
	"math/big"
	"net"
	"net/http"
	"os"
	"os/exec"
	"os/signal"
	"path/filepath"
	"time"
)

func randomDigits(n int64, width int) string {
	v, err := rand.Int(rand.Reader, big.NewInt(n))
	if err != nil {
		log.Fatal(err)
	}
	return fmt.Sprintf("%0*d", width, v)
}

// lanAddrs lists this PC's addresses in the home network, the one with a way out first.
func lanAddrs() (out []string) {
	first := ""
	if c, err := net.Dial("udp4", "192.0.2.1:9"); err == nil { // sends nothing: it only picks the route
		first = c.LocalAddr().(*net.UDPAddr).IP.String()
		c.Close()
		out = append(out, first)
	}
	all, _ := net.InterfaceAddrs()
	for _, a := range all {
		if n, ok := a.(*net.IPNet); ok && n.IP.IsPrivate() && n.IP.To4() != nil && n.IP.String() != first {
			out = append(out, n.IP.String())
		}
	}
	return
}

func findFfmpeg(dir string) string {
	for _, p := range []string{filepath.Join(dir, "coop", "phone", "ffmpeg.exe"), filepath.Join(dir, "ffmpeg.exe")} {
		if _, err := os.Stat(p); err == nil {
			return p
		}
	}
	p, err := exec.LookPath("ffmpeg")
	if err != nil && !errors.Is(err, exec.ErrDot) {
		return ""
	}
	return p
}

func main() {
	exe, _ := os.Executable()
	var o options
	port := flag.Int("port", 8099, "port of the page")
	quiet := flag.Bool("no-browser", false, "do not open the start page")
	flag.StringVar(&o.dir, "game", filepath.Dir(exe), "the game's folder")
	flag.StringVar(&o.encoder, "encoder", "", "libx264, h264_nvenc, h264_amf or h264_qsv; empty: the best that works")
	flag.StringVar(&o.ffmpeg, "ffmpeg", "", "path to ffmpeg")
	flag.IntVar(&o.width, "width", 1280, "picture sent to the phone")
	flag.IntVar(&o.height, "height", 720, "")
	flag.IntVar(&o.fps, "fps", 30, "frames per second")
	flag.IntVar(&o.kbps, "kbps", 8000, "bitrate")
	flag.IntVar(&o.modPort, "mod-port", 7799, "port for the game's mod, on this PC only")
	flag.Parse()

	fail := func(a ...any) {
		log.Print(a...)
		fmt.Println("Нажмите Enter, чтобы закрыть.")
		fmt.Scanln()
		os.Exit(1)
	}
	if o.ffmpeg == "" {
		if o.ffmpeg = findFfmpeg(o.dir); o.ffmpeg == "" {
			fail("Нет файла coop\\phone\\ffmpeg.exe. Распакуйте архив в папку игры целиком.")
		}
	}
	mod, err := newModLink(o.modPort, o.width, o.height)
	if err != nil {
		fail("SA-PHONE уже запущена. Закройте первое окно программы.")
	}
	l, err := net.Listen("tcp4", fmt.Sprintf(":%d", *port))
	if err != nil {
		fail("Порт ", *port, " занят другой программой: ", err)
	}
	if o.encoder == "" {
		o.encoder = pickEncoder(o.ffmpeg)
	}
	log.Print("Видео кодирует ", o.encoder)
	s, err := newServer(o, randomDigits(1_000_000, 6), mod)
	if err != nil {
		fail(err)
	}
	s.port = *port
	start := fmt.Sprintf("http://127.0.0.1:%d/pc?key=%s", *port, s.key)
	fmt.Println("Страница запуска:", start)
	fmt.Println("Не закрывайте это окно, пока играете.")
	if !*quiet {
		openBrowser(start)
	}
	go func() {
		c := make(chan os.Signal, 1)
		signal.Notify(c, os.Interrupt)
		<-c
		s.mu.Lock()
		if s.player != nil {
			s.player.close()
		}
		s.mu.Unlock()
		time.Sleep(300 * time.Millisecond)
		os.Exit(0)
	}()
	srv := &http.Server{Handler: s.handler(), ReadHeaderTimeout: 5 * time.Second}
	log.Fatal(srv.Serve(l))
}
