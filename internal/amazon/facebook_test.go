package amazon

import (
	"github.com/go-rod/rod/lib/proto"
	"maps"
	"testing"
)

func TestFacebookSession(t *testing.T) {
	values := []*proto.NetworkCookie{
		{Domain: ".facebook.com", Name: "c_user", Value: "42"},
		{Domain: ".facebook.com", Name: "xs", Value: "test"},
		{Domain: ".facebook.com", Name: "datr", Value: "device"},
		{Domain: ".facebook.com", Name: "extra", Value: "other"},
		{Domain: ".unrelated.example", Name: "xs", Value: "wrong"},
	}
	session, err := facebookSession(values)
	if err != nil || len(session) != 3 || session["xs"] != "test" {
		t.Fatal("expected only required Facebook session values")
	}
	for _, omit := range []int{0, 1, 2} {
		copyValues := append([]*proto.NetworkCookie{}, values...)
		if _, err := facebookSession(append(copyValues[:omit], copyValues[omit+1:]...)); err == nil {
			t.Errorf("accepted missing %s", values[omit].Name)
		}
	}
	values[0].Value = "-1"
	if _, err := facebookSession(values); err == nil {
		t.Fatal("accepted invalid ID")
	}
}

func TestFacebookSessionFromPrivateProfile(t *testing.T) {
	b := openTestBrowser(t)
	page, err := b.openTab(t.Context(), "about:blank")
	if err != nil {
		t.Fatal(err)
	}
	if _, err = b.FacebookSession(t.Context()); err == nil {
		t.Fatal("empty profile accepted")
	}
	want := map[string]string{"xs": "fixture", "c_user": "123", "datr": "device"}
	var cookies []*proto.NetworkCookieParam
	for name, value := range want {
		cookies = append(cookies, &proto.NetworkCookieParam{Name: name, Value: value, Domain: ".facebook.com", Path: "/", Secure: true, HTTPOnly: true})
	}
	if err := page.SetCookies(cookies); err != nil {
		t.Fatal(err)
	}
	got, err := b.FacebookSession(t.Context())
	if err != nil || !maps.Equal(got, want) {
		t.Fatal("did not read the synthetic signed-in session")
	}
}
