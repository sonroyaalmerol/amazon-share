package main

import (
	"bytes"
	"image"
	"image/jpeg"
	"io"
	"net/http"
	"strings"
	"testing"

	"go.mau.fi/whatsmeow"
)

const amazonPhoto = "https://m.media-amazon.com/images/I/"

func photoClient(t *testing.T) *http.Client {
	t.Helper()
	var data bytes.Buffer
	if err := jpeg.Encode(&data, image.NewGray(image.Rect(0, 0, 60, 30)), nil); err != nil {
		t.Fatal(err)
	}
	return newCatalogClient(catalogTransport(func(r *http.Request) (*http.Response, error) {
		if r.URL.Host != "m.media-amazon.com" || r.Header.Get("Authorization") != "" || !strings.Contains(r.URL.Path, "._SL") {
			t.Errorf("unexpected photo request %s", r.URL)
		}
		body := data.Bytes()
		code := 200
		switch {
		case strings.Contains(r.URL.Path, "gone"):
			code = 404
		case strings.Contains(r.URL.Path, "broken"):
			body = []byte("not a photo")
		}
		return &http.Response{StatusCode: code, Body: io.NopCloser(bytes.NewReader(body))}, nil
	}))
}

func TestComposePhotos(t *testing.T) {
	a, b, c := amazonPhoto+"a.jpg", amazonPhoto+"b.jpg", amazonPhoto+"c.jpg"
	for _, tc := range []struct {
		name   string
		photos []photo
		size   image.Point
		fails  bool
	}{
		{"none", nil, image.Point{}, false},
		{"no link", []photo{{}}, image.Point{}, false},
		{"one", []photo{{url: a}}, image.Pt(800, 800), false},
		{"choices", []photo{{a, 1}, {b, 2}, {c, 3}, {a, 4}, {b, 12}}, image.Pt(1200, 800), false},
		{"four", []photo{{a, 1}, {b, 2}, {c, 3}, {a, 4}}, image.Pt(800, 800), false},
		{"sizes sharing a photo", []photo{{a, 1}, {a, 2}}, image.Point{}, false},
		{"one missing", []photo{{a, 1}, {amazonPhoto + "gone.jpg", 2}, {b, 3}}, image.Pt(800, 400), false},
		{"broken", []photo{{url: amazonPhoto + "broken.jpg"}}, image.Point{}, true},
		{"other host", []photo{{url: "https://example.com/images/I/a.jpg"}}, image.Point{}, true},
	} {
		data, size, err := composePhotos(t.Context(), photoClient(t), tc.photos)
		if (err != nil) != tc.fails || size != tc.size || (len(data) > 0) != (tc.size != image.Point{}) {
			t.Errorf("%s gave %d bytes, %v, %v", tc.name, len(data), size, err)
		}
	}
}

func TestPhotoMessage(t *testing.T) {
	msg, err := photoMessage(whatsmeow.UploadResponse{DirectPath: "/x", ObjectID: "1", MediaKey: []byte("key"), FileLength: 9}, image.Pt(800, 400))
	if err != nil {
		t.Fatal(err)
	}
	got, err := msg.GetPayload().GetContent().GetImageMessage().Decode()
	if err != nil || got.GetAncillary().GetWidth() != 800 || got.GetIntegral().GetTransport().GetAncillary().GetThumbnail().GetThumbnailHeight() != 400 {
		t.Fatalf("got %v, %v", got, err)
	}
}

func TestPhotosFollowTheConversation(t *testing.T) {
	const page = `{"asin":"B012345678","title":"Hat","ready":true,"images":["` + amazonPhoto + `black.jpg"],
		"variants":{"B012345678":{"color_name":"Black"},"B012345679":{"color_name":"Pink"}},
		"variant_images":{"B012345678":"` + amazonPhoto + `black.jpg","B012345679":"` + amazonPhoto + `pink.jpg"}}`
	client := newCatalogClient(catalogTransport(func(r *http.Request) (*http.Response, error) {
		if r.URL.Path == "/v1/orders" {
			return eventPage(`{"orders":[]}`), nil
		}
		return eventPage(page), nil
	}))
	c := conversation{client: client, sender: "123", token: "member", db: trackingDB(t, ":memory:")}
	c.handle(t.Context(), "asin B012345678", "1")
	if len(c.photos) != 1 || c.photos[0] != (photo{amazonPhoto + "black.jpg", 0}) {
		t.Fatalf("product photos %v", c.photos)
	}
	c.handle(t.Context(), "choices", "2")
	if len(c.photos) != 2 || c.photos[1] != (photo{amazonPhoto + "pink.jpg", 2}) {
		t.Fatalf("choice photos %v", c.photos)
	}
	c.handle(t.Context(), "add 1", "3")
	if len(c.photos) != 0 {
		t.Fatalf("cart repeated photos %v", c.photos)
	}
	c.review(order{selection: c.draft, Quote: &quote{ID: "abcdefghij"}}, capabilities{})
	if len(c.photos) != 1 || c.photos[0].url != amazonPhoto+"black.jpg" {
		t.Fatalf("review photos %v", c.photos)
	}
}
