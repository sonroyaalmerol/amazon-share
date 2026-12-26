package main

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"os"
	"time"

	"go.mau.fi/mautrix-meta/pkg/messagix/cookies"
)

func (cfg config) validSession() bool {
	self := cfg.Cookies[cookies.FBCookieCUser]
	_, allowed := cfg.Members[self]
	return validID(self) && !allowed && cfg.Cookies[cookies.FBCookieXS] != "" && cfg.Cookies[cookies.MetaCookieDatr] != ""
}

func (cfg config) withSession() (config, error) {
	f, err := os.Open("session.json")
	if err != nil {
		return config{}, err
	}
	defer f.Close()
	info, err := f.Stat()
	if err != nil || !info.Mode().IsRegular() || info.Mode().Perm()&0077 != 0 {
		return config{}, errors.New("session.json requires mode 0600")
	}
	cfg.Cookies = nil
	d := json.NewDecoder(f)
	if d.Decode(&cfg.Cookies) != nil || d.Decode(new(any)) != io.EOF || !cfg.validSession() {
		return config{}, errors.New("invalid Facebook session or sender matches login")
	}
	return cfg, nil
}

func writeStatus(status string) error {
	f, err := os.CreateTemp(".", ".messenger-status-*")
	if err != nil {
		return err
	}
	defer os.Remove(f.Name())
	err = json.NewEncoder(f).Encode(map[string]string{"status": status})
	if closeErr := f.Close(); err != nil || closeErr != nil {
		return errors.New("cannot write Messenger status")
	}
	return os.Rename(f.Name(), "messenger-status.json")
}

type login func(context.Context, config, func(string)) error

func (start login) launch(ctx context.Context, cfg config) (context.CancelFunc, <-chan string, <-chan error) {
	session, cancel := context.WithCancel(ctx)
	events := make(chan string, 4)
	result := make(chan error, 1)
	go func() {
		result <- start(session, cfg, func(status string) {
			select {
			case events <- status:
			case <-session.Done():
			}
		})
	}()
	return cancel, events, result
}

func sameSession(a, b os.FileInfo) bool {
	if a == nil || b == nil {
		return a == b
	}
	return os.SameFile(a, b) && a.ModTime() == b.ModTime() && a.Mode() == b.Mode()
}

func supervise(ctx context.Context, cfg config, ticks <-chan time.Time, start login) error {
	var previous os.FileInfo
	var updates <-chan string
	var done <-chan error
	var cancel context.CancelFunc
	stop := func() {
		if done != nil {
			cancel()
			<-done
			done, updates = nil, nil
		}
	}
	defer stop()
	status := ""
	var heartbeat time.Time
	for {
		info, err := os.Stat("session.json")
		missing := errors.Is(err, os.ErrNotExist)
		if err != nil && !missing {
			return errors.New("cannot inspect session.json")
		}
		if status == "" || !sameSession(previous, info) {
			stop()
			previous = info
			current := cfg
			if !missing {
				cfg.Cookies = nil
				current, err = cfg.withSession()
			}
			switch {
			case !missing && err != nil:
				fmt.Fprintln(os.Stderr, err)
				status = "failed"
			case current.Cookies == nil:
				status = "waiting"
			default:
				status = "connecting"
				cancel, updates, done = start.launch(ctx, current)
			}
			heartbeat = time.Time{}
		}
		if heartbeat.IsZero() {
			fmt.Fprintln(os.Stderr, "Messenger", status)
		}
		if !time.Now().Before(heartbeat) {
			if err := writeStatus(status); err != nil {
				return err
			}
			heartbeat = time.Now().Add(15 * time.Second)
		}
		select {
		case <-ctx.Done():
			stop()
			return writeStatus("stopped")
		case <-ticks:
		case status = <-updates:
			heartbeat = time.Time{}
		case err := <-done:
			if err != nil {
				fmt.Fprintln(os.Stderr, err)
			}
			cancel()
			done, updates = nil, nil
			status = "failed"
			heartbeat = time.Time{}
		}
	}
}
