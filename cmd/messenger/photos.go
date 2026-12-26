package main

import (
	"bytes"
	"context"
	"errors"
	"image"
	"image/color"
	"image/draw"
	_ "image/gif"
	"image/jpeg"
	_ "image/png"
	"io"
	"net/http"
	"net/url"
	"path"
	"strconv"
	"strings"
	"sync"
	"time"

	"go.mau.fi/whatsmeow"
	"go.mau.fi/whatsmeow/proto/waCommon"
	app "go.mau.fi/whatsmeow/proto/waConsumerApplication"
	"go.mau.fi/whatsmeow/proto/waMediaTransport"
	"go.mau.fi/whatsmeow/types"
	xdraw "golang.org/x/image/draw"
	"golang.org/x/image/font"
	"golang.org/x/image/font/gofont/gobold"
	"golang.org/x/image/font/opentype"
	"golang.org/x/image/math/fixed"
)

// photo is an Amazon product picture. A number is drawn on it when it stands for a listed choice.
type photo struct {
	url    string
	number int
}

const (
	tileSize      = 400
	maxPhotoBytes = 5 << 20
	maxPhotoSide  = 4000
	maxPhotos     = 9
)

func (p product) photo() string {
	if len(p.Images) > 0 {
		return p.Images[0]
	}
	return p.VariantImages[p.ASIN]
}

// photoURL accepts only Amazon's picture hosts and asks for a copy of at most the given size.
func photoURL(raw string, size int) string {
	u, err := url.Parse(raw)
	if err != nil || u.Scheme != "https" || u.User != nil || !strings.HasPrefix(u.Path, "/images/I/") ||
		u.Host != "m.media-amazon.com" && u.Host != "images-na.ssl-images-amazon.com" {
		return ""
	}
	ext := path.Ext(u.Path)
	u.Path = strings.TrimSuffix(u.Path, ext) + "._SL" + strconv.Itoa(size) + "_" + ext
	u.RawPath, u.RawQuery, u.Fragment = "", "", ""
	return u.String()
}

func fetchPhoto(ctx context.Context, client *http.Client, raw string, size int) (image.Image, error) {
	link := photoURL(raw, size)
	if link == "" {
		return nil, errors.New("not an Amazon photo")
	}
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, link, nil)
	if err != nil {
		return nil, err
	}
	resp, err := client.Do(req)
	if err != nil {
		return nil, errors.New("photo unavailable")
	}
	defer resp.Body.Close()
	if resp.StatusCode != http.StatusOK {
		return nil, httpError(resp.StatusCode)
	}
	data, err := io.ReadAll(io.LimitReader(resp.Body, maxPhotoBytes+1))
	if err != nil || len(data) > maxPhotoBytes {
		return nil, errors.New("photo too large")
	}
	cfg, _, err := image.DecodeConfig(bytes.NewReader(data))
	if err != nil || cfg.Width < 1 || cfg.Height < 1 || cfg.Width > maxPhotoSide || cfg.Height > maxPhotoSide {
		return nil, errors.New("unreadable photo")
	}
	img, _, err := image.Decode(bytes.NewReader(data))
	return img, err
}

// composePhotos returns one JPEG: the photo itself, or a grid when there are several.
func composePhotos(ctx context.Context, client *http.Client, photos []photo) ([]byte, image.Point, error) {
	var wanted []photo
	different := map[string]bool{}
	numbered := false
	for _, p := range photos {
		if p.url != "" && len(wanted) < maxPhotos {
			wanted = append(wanted, p)
			different[p.url] = true
			numbered = numbered || p.number > 0
		}
	}
	// Sizes of one color share a photo, so a grid of them would not help anyone choose.
	if len(wanted) == 0 || numbered && len(different) < 2 {
		return nil, image.Point{}, nil
	}
	size := tileSize
	if len(wanted) == 1 {
		size = 800
	}
	loaded := make([]image.Image, len(wanted))
	var group sync.WaitGroup
	for i, p := range wanted {
		group.Go(func() { loaded[i], _ = fetchPhoto(ctx, client, p.url, size) })
	}
	group.Wait()
	var images []image.Image
	var labels []int
	for i, img := range loaded {
		if img != nil {
			images = append(images, img)
			labels = append(labels, wanted[i].number)
		}
	}
	if len(images) == 0 {
		return nil, image.Point{}, errors.New("no photo could be loaded")
	}
	columns := min(len(images), 3)
	if len(images) == 4 {
		columns = 2
	}
	rows := (len(images) + columns - 1) / columns
	canvas := image.NewRGBA(image.Rect(0, 0, columns*size, rows*size))
	draw.Draw(canvas, canvas.Bounds(), image.White, image.Point{}, draw.Src)
	for i, img := range images {
		corner := image.Pt(i%columns*size, i/columns*size)
		b := img.Bounds()
		scale := min(float64(size-20)/float64(b.Dx()), float64(size-20)/float64(b.Dy()))
		w, h := max(1, int(float64(b.Dx())*scale)), max(1, int(float64(b.Dy())*scale))
		at := corner.Add(image.Pt((size-w)/2, (size-h)/2))
		xdraw.CatmullRom.Scale(canvas, image.Rect(at.X, at.Y, at.X+w, at.Y+h), img, b, xdraw.Over, nil)
		if labels[i] > 0 {
			if err := drawNumber(canvas, corner, labels[i]); err != nil {
				return nil, image.Point{}, err
			}
		}
	}
	var out bytes.Buffer
	err := jpeg.Encode(&out, canvas, &jpeg.Options{Quality: 85})
	return out.Bytes(), canvas.Bounds().Size(), err
}

var numberFont = sync.OnceValues(func() (*opentype.Font, error) { return opentype.Parse(gobold.TTF) })

func drawNumber(canvas *image.RGBA, corner image.Point, number int) error {
	parsed, err := numberFont()
	if err != nil {
		return err
	}
	face, err := opentype.NewFace(parsed, &opentype.FaceOptions{Size: 48, DPI: 72})
	if err != nil {
		return err
	}
	defer face.Close()
	const radius = 38
	center := corner.Add(image.Pt(radius+10, radius+10))
	for y := -radius; y <= radius; y++ {
		for x := -radius; x <= radius; x++ {
			if x*x+y*y <= radius*radius {
				canvas.Set(center.X+x, center.Y+y, color.RGBA{0x11, 0x55, 0xcc, 0xff})
			}
		}
	}
	text := strconv.Itoa(number)
	d := font.Drawer{Dst: canvas, Src: image.White, Face: face}
	d.Dot = fixed.Point26_6{X: fixed.I(center.X) - d.MeasureString(text)/2, Y: fixed.I(center.Y + 17)}
	d.DrawString(text)
	return nil
}

func photoMessage(up whatsmeow.UploadResponse, size image.Point) (*app.ConsumerApplication, error) {
	mime := "image/jpeg"
	now := time.Now().Unix()
	w, h := uint32(size.X), uint32(size.Y)
	img := &app.ConsumerApplication_ImageMessage{Caption: &waCommon.MessageText{}}
	err := img.Set(&waMediaTransport.ImageTransport{
		Integral: &waMediaTransport.ImageTransport_Integral{Transport: &waMediaTransport.WAMediaTransport{
			Integral: &waMediaTransport.WAMediaTransport_Integral{
				FileSHA256: up.FileSHA256, MediaKey: up.MediaKey, FileEncSHA256: up.FileEncSHA256,
				DirectPath: &up.DirectPath, MediaKeyTimestamp: &now,
			},
			Ancillary: &waMediaTransport.WAMediaTransport_Ancillary{
				FileLength: &up.FileLength, Mimetype: &mime, ObjectID: &up.ObjectID,
				// The phone apps refuse to show a photo without thumbnail dimensions.
				Thumbnail: &waMediaTransport.WAMediaTransport_Ancillary_Thumbnail{ThumbnailWidth: &w, ThumbnailHeight: &h},
			},
		}},
		Ancillary: &waMediaTransport.ImageTransport_Ancillary{Height: &h, Width: &w},
	})
	if err != nil {
		return nil, err
	}
	return &app.ConsumerApplication{Payload: &app.ConsumerApplication_Payload{
		Payload: &app.ConsumerApplication_Payload_Content{Content: &app.ConsumerApplication_Content{
			Content: &app.ConsumerApplication_Content_ImageMessage{ImageMessage: img},
		}},
	}}, nil
}

func sendPhotos(ctx context.Context, client *whatsmeow.Client, sender string, photos []photo) error {
	ctx, cancel := context.WithTimeout(ctx, 20*time.Second)
	defer cancel()
	load, stop := context.WithTimeout(ctx, 8*time.Second)
	defer stop()
	data, size, err := composePhotos(load, catalogClient, photos)
	if err != nil || data == nil {
		return err
	}
	uploaded, err := client.Upload(ctx, data, whatsmeow.MediaImage)
	if err != nil {
		return errors.New("upload failed")
	}
	msg, err := photoMessage(uploaded, size)
	if err != nil {
		return err
	}
	if _, err := client.SendFBMessage(ctx, types.NewJID(sender, types.MessengerServer), msg, nil); err != nil {
		return errors.New("send failed")
	}
	return nil
}
