// Copyright 2026 Attimis Corporation
// SPDX-License-Identifier: Apache-2.0 OR Apache-2.0 WITH LLVM-exception

package imageconverter

import (
	"bytes"
	"image"
	"image/color"
	"image/jpeg"
	"image/png"
	"io"
	"net"
	"net/http"
	"strconv"
	"testing"

	"github.com/attimis/noria/unstructured/header"
	"github.com/attimis/noria/unstructured/s3types"
	"github.com/attimis/obplugin/go/obplugin"
)

// redJPEG is a small all-red JPEG
func redJPEG(t *testing.T) []byte {
	t.Helper()
	const side = 8
	img := image.NewRGBA(image.Rect(0, 0, side, side))
	for x := range side {
		for y := range side {
			img.Set(x, y, color.RGBA{R: 255, A: 255})
		}
	}
	var buf bytes.Buffer
	if err := jpeg.Encode(&buf, img, &jpeg.Options{Quality: 100}); err != nil {
		t.Fatal(err)
	}

	return buf.Bytes()
}

// solidPNG is a small PNG filled with c
func solidPNG(t *testing.T, c color.NRGBA) []byte {
	t.Helper()
	const side = 8
	img := image.NewNRGBA(image.Rect(0, 0, side, side))
	for x := range side {
		for y := range side {
			img.SetNRGBA(x, y, c)
		}
	}
	var buf bytes.Buffer
	if err := png.Encode(&buf, img); err != nil {
		t.Fatal(err)
	}

	return buf.Bytes()
}

// convert sends a data store response with body to the plugin
// and returns the plugin's response and body
func convert(t *testing.T, processing string, status int, body []byte) (*http.Response, []byte) {
	t.Helper()

	return convertObject(t, processing, status, body, s3types.NoKey)
}

// convertObject is convert for the response to a request for the object name
func convertObject(
	t *testing.T,
	processing string,
	status int,
	body []byte,
	name s3types.Key,
) (*http.Response, []byte) {
	t.Helper()
	ln, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	srv := obplugin.NewServer("", map[obplugin.Name]http.Handler{Name: Plugin()})
	go func() { _ = srv.Serve(ln) }()
	t.Cleanup(func() { _ = srv.Close() })

	res := &http.Response{
		StatusCode:    status,
		ProtoMajor:    1,
		ProtoMinor:    1,
		Header:        http.Header{},
		ContentLength: int64(len(body)),
		Body:          io.NopCloser(bytes.NewReader(body)),
	}
	header.Set(res.Header, header.HETag, header.Value(`"original"`))
	header.Set(res.Header, header.HContentLength, header.Value(strconv.Itoa(len(body))))
	meta := &obplugin.MsgMeta{
		Config:     obplugin.Config{ExtraConf: map[obplugin.CfgKey]string{ProcessingType: processing}},
		MimeType:   http.DetectContentType(body),
		ObjectName: name,
	}
	target := &obplugin.Target{HostPort: ln.Addr().String(), Name: Name, Action: obplugin.PostResponse}
	_, out, err := obplugin.CallResponse(obplugin.NewClient(), target, meta, res)
	if err != nil {
		t.Fatal(err)
	}
	got, err := io.ReadAll(out.Body)
	if err != nil {
		t.Fatal(err)
	}
	if err := out.Body.Close(); err != nil {
		t.Fatal(err)
	}

	return out, got
}

// centerRGB decodes a JPEG and returns its center pixel, 8 bits per channel
func centerRGB(t *testing.T, raw []byte) (r, g, b int) {
	t.Helper()
	img, err := jpeg.Decode(bytes.NewReader(raw))
	if err != nil {
		t.Fatal(err)
	}
	bounds := img.Bounds()
	cr, cg, cb, _ := img.At(bounds.Dx()/2, bounds.Dy()/2).RGBA()

	return int(cr >> 8), int(cg >> 8), int(cb >> 8)
}

// centerPNG decodes raw, checks it is a PNG and returns its center pixel, not premultiplied
func centerPNG(t *testing.T, raw []byte) color.NRGBA {
	t.Helper()
	img, format, err := image.Decode(bytes.NewReader(raw))
	if err != nil || format != "png" {
		t.Fatalf("format %q, err %v", format, err)
	}
	bounds := img.Bounds()
	c, ok := color.NRGBAModel.Convert(img.At(bounds.Dx()/2, bounds.Dy()/2)).(color.NRGBA)
	if !ok {
		t.Fatal("not an NRGBA color")
	}

	return c
}

// near reports whether a and b differ by at most the JPEG rounding tolerance
func near(a, b int) bool {
	const tolerance = 8

	return a-b <= tolerance && b-a <= tolerance
}

func TestConverterGrayscale(t *testing.T) {
	out, body := convert(t, ConvertToGrayscale, http.StatusOK, redJPEG(t))
	if out.StatusCode != http.StatusOK {
		t.Errorf("status %d", out.StatusCode)
	}
	// the converted image is not the stored object: other ETag, length not known
	if got := header.GetFirst(out.Header, header.HETag); got != `"original-converted"` {
		t.Errorf("ETag %s", got)
	}
	if out.ContentLength != -1 || header.GetFirst(out.Header, header.HContentLength) != "" {
		t.Errorf("length %d", out.ContentLength)
	}
	if header.GetFirst(out.Header, header.HLastModified) == "" {
		t.Error("no Last-Modified")
	}
	r, g, b := centerRGB(t, body)
	if !near(r, g) || !near(g, b) {
		t.Errorf("not gray: %d %d %d", r, g, b)
	}
	if !near(r, 255/3) {
		t.Errorf("red not averaged: %d", r)
	}
}

func TestConverterNegate(t *testing.T) {
	for _, processing := range []string{InvertToNegative, "", "unknown"} {
		out, body := convert(t, processing, http.StatusOK, redJPEG(t))
		if out.StatusCode != http.StatusOK {
			t.Errorf("%q: status %d", processing, out.StatusCode)
		}
		if r, g, b := centerRGB(t, body); !near(r, 0) || !near(g, 255) || !near(b, 255) {
			t.Errorf("%q: not cyan: %d %d %d", processing, r, g, b)
		}
	}
}

// the converted image is named after the object, with the processing suffix
func TestConverterDisposition(t *testing.T) {
	for _, tc := range []struct {
		processing string
		status     int
		body       []byte
		name       s3types.Key
		want       header.Value
	}{
		{ConvertToGrayscale, http.StatusOK, redJPEG(t), "photo.jpg", "inline; filename=photo-grayscale.jpg"},
		{InvertToNegative, http.StatusOK, redJPEG(t), "photo.jpg", "inline; filename=photo-inverted.jpg"},
		{ConvertToGrayscale, http.StatusOK, redJPEG(t), s3types.NoKey, ""},
		// not modified: no suffix
		{ConvertToGrayscale, http.StatusOK, []byte("not an image"), "photo.jpg", ""},
		{ConvertToGrayscale, http.StatusNotFound, []byte("no such key"), "photo.jpg", ""},
	} {
		out, _ := convertObject(t, tc.processing, tc.status, tc.body, tc.name)
		if got := header.GetFirst(out.Header, header.HContentDisposition); got != tc.want {
			t.Errorf("%s %d %q: disposition %q, want %q", tc.processing, tc.status, tc.name, got, tc.want)
		}
	}
}

// a stored disposition keeps its type, only the filename changes
func TestDispositionKeepsStored(t *testing.T) {
	got := disposition(`attachment; filename="old name.jpg"`, "photo.jpg", grayscaleSuffix)
	if got != "attachment; filename=photo-grayscale.jpg" {
		t.Errorf("stored: %q", got)
	}
	if got := disposition("", "photo", invertedSuffix); got != "inline; filename=photo-inverted" {
		t.Errorf("none stored: %q", got)
	}
}

// a PNG is converted and stays a PNG
func TestConverterPNGGrayscale(t *testing.T) {
	out, body := convert(t, ConvertToGrayscale, http.StatusOK, solidPNG(t, color.NRGBA{R: 255, A: 255}))
	if out.StatusCode != http.StatusOK {
		t.Errorf("status %d", out.StatusCode)
	}
	c := centerPNG(t, body)
	if !near(int(c.R), int(c.G)) || !near(int(c.G), int(c.B)) || !near(int(c.R), 255/3) || c.A != 255 {
		t.Errorf("not the gray of red: %v", c)
	}
}

// a semi-transparent pixel is inverted in its color and keeps its alpha
func TestConverterPNGInvertAlpha(t *testing.T) {
	const half = 128
	_, body := convert(t, InvertToNegative, http.StatusOK, solidPNG(t, color.NRGBA{R: 255, A: half}))
	c := centerPNG(t, body)
	if !near(int(c.R), 0) || !near(int(c.G), 255) || !near(int(c.B), 255) || c.A != half {
		t.Errorf("not cyan at half alpha: %v", c)
	}
}

// a response that is not a whole object, or not an image, passes unchanged
func TestConverterPassThrough(t *testing.T) {
	out, body := convert(t, ConvertToGrayscale, http.StatusNotFound, []byte("no such key"))
	if out.StatusCode != http.StatusNotFound || string(body) != "no such key" {
		t.Errorf("404: status %d, body %q", out.StatusCode, body)
	}

	// a JPEG mimetype with a body that does not decode
	broken := append([]byte{0xFF, 0xD8, 0xFF}, "not an image"...)
	out, body = convert(t, ConvertToGrayscale, http.StatusOK, broken)
	if out.StatusCode != http.StatusOK || !bytes.Equal(body, broken) {
		t.Errorf("broken image: status %d, body %q", out.StatusCode, body)
	}
	if got := header.GetFirst(out.Header, header.HETag); got != `"original"` {
		t.Errorf("ETag %s", got)
	}
	if out.ContentLength != int64(len(broken)) {
		t.Errorf("length %d", out.ContentLength)
	}
}
