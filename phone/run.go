package main

import (
	"bytes"
	"encoding/binary"
	"errors"
	"fmt"
	"log"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"sync"
	"time"
)

type save struct {
	Slot int    `json:"slot"`
	When string `json:"when"`
}

// runner starts the two copies of the game: the PC's player hosts, the phone's joins once the host is up.
type runner struct {
	mu      sync.Mutex
	running bool
	step    string
	problem string
}

func (r *runner) set(step, problem string) {
	r.mu.Lock()
	r.step, r.problem = step, problem
	r.mu.Unlock()
	if problem != "" {
		log.Print(problem)
	}
}

func (r *runner) state() (string, string) {
	r.mu.Lock()
	defer r.mu.Unlock()
	return r.step, r.problem
}

func (r *runner) saves() []save {
	out := []save{}
	dir := filepath.Join(documents(), "GTA San Andreas User Files")
	for i := 1; i <= 8; i++ {
		if st, err := os.Stat(filepath.Join(dir, fmt.Sprintf("GTASAsf%d.b", i))); err == nil {
			out = append(out, save{i, st.ModTime().Format("02.01.2006 15:04")})
		}
	}
	return out
}

func findExe(dir string) string {
	for _, n := range []string{"gta_sa.exe", "gta-sa.exe"} {
		if p := filepath.Join(dir, n); exists(p) {
			return p
		}
	}
	return ""
}

func exists(p string) bool { _, err := os.Stat(p); return err == nil }

// isUS10 looks for the mark SA:COOP itself checks (0x94BF at 0x82457C), where it lies in the file.
func isUS10(exe string) bool {
	f, err := os.Open(exe)
	if err != nil {
		return false
	}
	defer f.Close()
	b := make([]byte, 4)
	_, err = f.ReadAt(b, 0x82457C-0x401000+0x400)
	return err == nil && binary.LittleEndian.Uint32(b) == 0x94BF
}

// check says what keeps the game in dir from starting, or nothing.
func (r *runner) check(dir string) string {
	exe := findExe(dir)
	switch {
	case exe == "" || !exists(filepath.Join(dir, "models", "gta3.img")):
		return "В этой папке нет GTA San Andreas. Распакуйте архив в папку игры, туда, где лежит gta_sa.exe, и запустите SA-PHONE.exe оттуда."
	case !isUS10(exe):
		return "Это не версия 1.0 US. Откатите игру до 1.0 US и запустите SA-PHONE.exe снова."
	case !exists(filepath.Join(dir, "coop.asi")) || !exists(filepath.Join(dir, "coop", "coop-server.exe")):
		return "Не хватает файлов мода. Распакуйте архив целиком. Если файлы удалил антивирус, добавьте папку игры в исключения."
	}
	return ""
}

// installLoader puts the ASI loader in a clean game, as SA:COOP's install.bat does. Another loader is left alone: the
// game's own vorbisFile.dll has its name inside in lower case, a loader in its place has not.
func installLoader(dir string) error {
	dll, hooked := filepath.Join(dir, "vorbisFile.dll"), filepath.Join(dir, "vorbisHooked.dll")
	if exists(hooked) {
		return nil
	}
	b, err := os.ReadFile(dll)
	if err != nil {
		return errors.New("в папке игры нет vorbisFile.dll")
	}
	if !bytes.Contains(b, []byte("vorbisfile.dll")) {
		return nil
	}
	loader, err := os.ReadFile(filepath.Join(dir, "coop", "loader", "vorbisFile.dll"))
	if err != nil {
		return errors.New("нет файла coop\\loader\\vorbisFile.dll, распакуйте архив целиком")
	}
	if err := os.Rename(dll, hooked); err != nil {
		return err
	}
	if err := os.WriteFile(dll, loader, 0o644); err != nil {
		os.Remove(dll)
		os.Rename(hooked, dll)
		return err
	}
	return nil
}

func ini(o options, role, slot int, password string, screenW, screenH int) string {
	name, mode, title, dir := "PC", "host", "GTA San Andreas (PC)", ""
	w, h := screenW, screenH
	if role == rolePhone {
		name, mode, title, dir = "Phone", "join", "GTA San Andreas (phone)", "phone-user"
		w, h, slot = o.width, o.height, 0
	}
	lines := []string{
		"; SA-PHONE пишет этот файл заново при каждом запуске",
		"[player]", "name = " + name, "language = ru",
		"[connect]", "auto_connect = 1", "mode = " + mode, "host = 127.0.0.1", "port = 7788", "password = " + password,
		fmt.Sprintf("load_slot = %d", slot), "max_players = 2",
		"[game]", "windowed = 1", "borderless = 1", fmt.Sprintf("width = %d", w), fmt.Sprintf("height = %d", h),
		"window_title = " + title, "multi_instance = 1", "run_in_background = 1", "no_pause_menu = 1", "user_dir = " + dir,
		"[phone]", fmt.Sprintf("port = %d", o.modPort), fmt.Sprintf("role = %d", role),
		fmt.Sprintf("width = %d", o.width), fmt.Sprintf("height = %d", o.height),
		"[voice]", "enabled = 0", "[discord]", "enabled = 0", "[steam]", "enabled = 0", "[lobby]", "public = 0",
		"[debug]", "firewall_prompt = 0", "server_data = phone-server", "",
	}
	return strings.Join(lines, "\r\n")
}

func launch(dir, exe, config string) (*exec.Cmd, error) {
	cmd := gameCommand(exe)
	cmd.Dir = dir
	cmd.Env = append(os.Environ(), "SACOOP_CONFIG="+config) // the mod's own way to run several copies
	return cmd, cmd.Start()
}

func (r *runner) start(o options, slot int, m *modLink) error {
	if p := r.check(o.dir); p != "" {
		return errors.New(p)
	}
	r.mu.Lock()
	if r.running {
		r.mu.Unlock()
		return errors.New("Игра уже запущена.")
	}
	r.running = true
	r.mu.Unlock()
	fail := func(err error) error {
		r.mu.Lock()
		r.running = false
		r.mu.Unlock()
		if errors.Is(err, os.ErrPermission) {
			return errors.New("Нет прав на запись в папку игры. Запустите SA-PHONE.exe от имени администратора или перенесите игру из Program Files.")
		}
		return fmt.Errorf("Не получилось подготовить игру: %w", err)
	}
	if err := installLoader(o.dir); err != nil {
		return fail(err)
	}
	password := randomDigits(1_000_000_000, 9)
	w, h := screenSize()
	for name, text := range map[string]string{
		"phone-pc.ini":     ini(o, rolePC, slot, password, w, h),
		"phone-copy.ini":   ini(o, rolePhone, slot, password, w, h),
		"phone-server.ini": "[server]\r\ninternet = 0\r\n",
	} {
		if err := os.WriteFile(filepath.Join(o.dir, "coop", name), []byte(text), 0o644); err != nil {
			return fail(err)
		}
	}
	exe := findExe(o.dir)
	pc, err := launch(o.dir, exe, "phone-pc.ini")
	if err != nil {
		return fail(err)
	}
	r.set("Запускается игра на ПК", "")
	ended := make(chan struct{})
	go func() { pc.Wait(); close(ended) }()
	go r.follow(o, exe, m, ended)
	return nil
}

func (r *runner) follow(o options, exe string, m *modLink, ended chan struct{}) {
	defer func() {
		r.mu.Lock()
		r.running = false
		r.mu.Unlock()
	}()
	const patience = 3 * time.Minute
	for from := time.Now(); ; {
		if f, _ := m.flags(rolePC); f&online != 0 {
			break
		}
		if time.Since(from) > patience {
			r.set("", "Игра на ПК не создала общую игру за 3 минуты. Посмотрите, нет ли ошибки в её окне, закройте её и начните снова.")
			<-ended
			return
		}
		select {
		case <-ended:
			r.set("", "Игра на ПК закрылась при запуске. Подробности в файле coop\\coop.log.")
			return
		case <-time.After(300 * time.Millisecond):
		}
	}
	r.set("Запускается копия для телефона", "")
	for {
		copyCmd, err := launch(o.dir, exe, "phone-copy.ini")
		if err != nil {
			r.set("", "Не запустилась копия для телефона: "+err.Error())
			<-ended
			return
		}
		began := time.Now()
		gone := make(chan struct{})
		go func() { copyCmd.Wait(); close(gone) }()
		r.set("Обе копии запущены", "")
		select {
		case <-ended: // nobody could close the phone's copy by hand
			copyCmd.Process.Kill()
			<-gone
			r.set("Игра закрыта", "")
			return
		case <-gone:
		}
		if time.Since(began) < time.Minute {
			r.set("", "Копия для телефона закрывается при запуске. Подробности в файле coop\\coop.log.")
			<-ended
			return
		}
		r.set("Копия для телефона закрылась, запускается снова", "")
	}
}
