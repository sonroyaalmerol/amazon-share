package amazon

import (
	"context"
	"errors"
	"strconv"

	"github.com/go-rod/rod/lib/proto"
)

const facebookURL = "https://www.facebook.com/"

func (b *Browser) FacebookLogin(ctx context.Context) error {
	_, err := b.openTab(ctx, facebookURL)
	return err
}

func (b *Browser) FacebookSession(ctx context.Context) (map[string]string, error) {
	pages, err := b.client.Context(ctx).Pages()
	if err != nil || len(pages) == 0 {
		return nil, errors.New("no Facebook login tab")
	}
	values, err := pages[0].Cookies([]string{facebookURL})
	if err != nil {
		return nil, err
	}
	return facebookSession(values)
}

func facebookSession(values []*proto.NetworkCookie) (map[string]string, error) {
	session := make(map[string]string)
	for _, c := range values {
		if c.Domain != ".facebook.com" && c.Domain != "www.facebook.com" {
			continue
		}
		switch c.Name {
		case "c_user", "xs", "datr":
			session[c.Name] = c.Value
		}
	}
	id, err := strconv.ParseInt(session["c_user"], 10, 64)
	if err != nil || id <= 0 || strconv.FormatInt(id, 10) != session["c_user"] || session["xs"] == "" || session["datr"] == "" {
		return nil, errors.New("incomplete Facebook login")
	}
	return session, nil
}
