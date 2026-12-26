package main

import (
	"context"
	"crypto/rand"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"syscall"
	"time"

	"github.com/sonroyaalmerol/amazon-share/internal/amazon"
)

type desktop struct {
	browser *amazon.Browser
	display *exec.Cmd
	dir     string
	service string
}

func (d *desktop) close() {
	if d.browser != nil {
		d.browser.Close()
	}
	if d.display != nil && d.display.Process != nil {
		d.display.Process.Signal(syscall.SIGTERM)
		d.display.Wait()
	}
	os.RemoveAll(d.dir)
}

func start(parent context.Context, service string) (*desktop, error) {
	var cfg struct{ Browser amazon.Config }
	data, err := os.ReadFile("config.json")
	if err != nil || json.Unmarshal(data, &cfg) != nil || cfg.Browser.Profile != "state/hexium" {
		return nil, errors.New("Check config.json and set browser.profile to state/hexium.")
	}
	if service == "facebook" {
		info, err := os.Stat("/private")
		if err != nil || !info.IsDir() || info.Mode().Perm()&0077 != 0 {
			return nil, errors.New("Messenger directory requires mode 0700")
		}
		cfg.Browser.Profile = "/private/hexium"
	}
	dir, err := os.MkdirTemp("", "display-")
	if err != nil {
		return nil, err
	}
	d := &desktop{dir: dir, service: service}
	ok := false
	defer func() {
		if !ok {
			d.close()
		}
	}()
	auth := filepath.Join(dir, "authority")
	if err = os.Setenv("XAUTHORITY", auth); err != nil {
		return nil, err
	}
	if err = os.Setenv("DISPLAY", ":97"); err != nil {
		return nil, err
	}
	var key [16]byte
	rand.Read(key[:])
	cmd := exec.Command("xauth", "-f", auth)
	cmd.Stdin = strings.NewReader(fmt.Sprintf("add :97 . %x\n", key))
	if cmd.Run() != nil {
		return nil, errors.New("Could not secure the virtual display.")
	}
	d.display = exec.Command("Xvfb", ":97", "-screen", "0", "1440x1000x24", "-nolisten", "tcp", "-auth", auth)
	if d.display.Start() != nil {
		return nil, errors.New("Could not launch the virtual display.")
	}
	ctx, cancel := context.WithTimeout(parent, 5*time.Second)
	defer cancel()
	for exec.CommandContext(ctx, "xdpyinfo").Run() != nil {
		select {
		case <-ctx.Done():
			return nil, errors.New("Virtual display unavailable.")
		case <-time.After(50 * time.Millisecond):
		}
	}
	d.browser, err = amazon.Open(cfg.Browser, true)
	if err != nil {
		return nil, fmt.Errorf("Could not open Hexium. Check profile access and stop the API for Amazon login. %w", err)
	}
	nav, stop := context.WithTimeout(parent, 40*time.Second)
	defer stop()
	if service == "amazon" {
		err = d.browser.Login(nav)
	} else {
		err = d.browser.FacebookLogin(nav)
	}
	if err != nil {
		return nil, errors.New("Could not open the sign-in page. Check the server connection.")
	}
	ok = true
	return d, nil
}

func save(path string, value any) error {
	f, err := os.CreateTemp(filepath.Dir(path), ".login-")
	if err != nil {
		return err
	}
	defer os.Remove(f.Name())
	err = json.NewEncoder(f).Encode(value)
	closeErr := f.Close()
	if err != nil {
		return err
	}
	if closeErr != nil {
		return closeErr
	}
	return os.Rename(f.Name(), path)
}

func (d *desktop) finish() error {
	ctx, cancel := context.WithTimeout(context.Background(), 45*time.Second)
	defer cancel()
	if d.service == "amazon" {
		if _, err := d.browser.Check(ctx); err != nil {
			return errors.New("Could not verify Amazon sign-in and cart. Complete any prompts and try again.")
		}
		return save("state/amazon-verified.json", time.Now())
	}
	session, err := d.browser.FacebookSession(ctx)
	if err != nil {
		return errors.New("Facebook sign-in is incomplete. Finish signing in and try again.")
	}
	return save("/private/session.json", session)
}

func serveVNC(ctx context.Context, ws net.Conn) error {
	pair, err := syscall.Socketpair(syscall.AF_UNIX, syscall.SOCK_STREAM|syscall.SOCK_CLOEXEC, 0)
	if err != nil {
		return err
	}
	child := os.NewFile(uintptr(pair[0]), "child")
	parent := os.NewFile(uintptr(pair[1]), "parent")
	defer parent.Close()
	cmd := exec.CommandContext(ctx, "x11vnc", "-inetd", "-nopw", "-quiet", "-noclipboard", "-noxdamage", "-display", ":97")
	cmd.Stdin, cmd.Stdout = child, child
	err = cmd.Start()
	child.Close()
	if err != nil {
		return err
	}
	defer func() { cmd.Process.Kill(); cmd.Wait() }()
	defer ws.Close()
	go func() { io.Copy(parent, ws); cmd.Process.Kill() }()
	_, err = io.Copy(ws, parent)
	return err
}
