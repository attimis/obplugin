// Copyright 2026 Attimis Corporation
// SPDX-License-Identifier: Apache-2.0 OR Apache-2.0 WITH LLVM-exception

// Package imageconverter is an example plugin: a simple, extremely
// inefficient image converter that changes the JPEG and PNG images
// of the responses it receives.
package imageconverter

import (
	"bytes"
	"image"
	"image/color"
	"image/jpeg"
	"image/png"
	"io"
	"log/slog"
	"mime"
	"net/http"
	"path"
	"strings"
	"time"

	"github.com/attimis/noria/unstructured/errs"
	"github.com/attimis/noria/unstructured/header"
	"github.com/attimis/noria/unstructured/s3types"
	"github.com/attimis/obplugin/go/obplugin"
)

type (
	// ImageCopy is an image and its converted copy
	ImageCopy struct {
		source      image.Image
		destination *image.RGBA
		// format of source, as image.Decode names it: Save writes the same one
		format string
	}
)

const (
	// Name of the plugin
	Name obplugin.Name = "imageconverter"

	// ProcessingType is the extra configuration key that selects the conversion
	ProcessingType obplugin.CfgKey = "processing_type"
	// Copy value of ProcessingType
	Copy string = "copy"
	// ConvertToGrayscale value of ProcessingType
	ConvertToGrayscale string = "grayscale"
	// InvertToNegative value of ProcessingType, also used for every other value
	InvertToNegative string = "negate"

	jpegQuality = 90
	// pngFormat the image.Decode name of the PNG format
	pngFormat = "png"
	// etagSuffix marks the ETag of a converted image: it differs from the
	// stored object's, and the dash keeps clients from reading it as an MD5
	etagSuffix = "-converted"
	// grayscaleSuffix and invertedSuffix end the filename of a converted image
	grayscaleSuffix = "grayscale"
	invertedSuffix  = "inverted"
)

// Plugin returns the image converter plugin
func Plugin() obplugin.Funcs {
	return obplugin.Funcs{Response: convertResponse}
}

// NewImage - creates new image based on a reader
func NewImage(sourceReader io.Reader) (*ImageCopy, error) {
	var img ImageCopy
	var err error
	img.source, img.format, err = image.Decode(sourceReader)
	if err != nil {
		return nil, errs.Wrap(err)
	}

	return &img, nil
}

// Save - writes image into a writer, in the format of the source image
func (i *ImageCopy) Save(destinationWriter io.Writer) error {
	if i.destination == nil {
		i.Copy()
	}
	if i.format == pngFormat {
		return errs.Wrap(png.Encode(destinationWriter, i.destination))
	}

	return errs.Wrap(jpeg.Encode(destinationWriter, i.destination, &jpeg.Options{Quality: jpegQuality}))
}

func (i *ImageCopy) process(f func(c color.Color) color.Color) {
	sz := i.source.Bounds().Size()
	copyData := false
	if i.destination == nil {
		i.destination = image.NewRGBA(image.Rect(0, 0, sz.X, sz.Y))
		copyData = true
	}

	for x := range sz.X {
		for y := range sz.Y {
			var c color.Color

			if copyData {
				c = i.source.At(x, y)
			} else {
				c = i.destination.At(x, y)
			}
			i.destination.Set(x, y, f(c))
		}
	}
}

// Copy - copies image without change
func (i *ImageCopy) Copy() {
	i.destination = nil
	i.process(func(c color.Color) color.Color {
		return c
	})
}

// Grayscale - changes every pixel in the image to grayscale average of red green and blue.
func (i *ImageCopy) Grayscale() {
	i.process(func(c color.Color) color.Color {
		r, g, b, a := c.RGBA()
		r = (r + g + b) / 3

		return color.RGBA64{uint16(r), uint16(r), uint16(r), uint16(a)}
	})
}

// Invert - changes every pixel in the image to the negative (in photographic sense) color.
// The channels are alpha-premultiplied, so they are inverted against alpha:
// a channel larger than alpha is not a valid color.
func (i *ImageCopy) Invert() {
	i.process(func(c color.Color) color.Color {
		r, g, b, a := c.RGBA()
		r = a - r
		g = a - g
		b = a - b

		return color.RGBA64{uint16(r), uint16(g), uint16(b), uint16(a)}
	})
}

// convertResponse changes the image of a response as the configuration asks
func convertResponse(c *obplugin.Call, in *http.Response) error {
	if mt := c.Meta.MimeType; mt != "image/jpeg" && mt != "image/png" {
		return nil
	}
	start := time.Now()
	processing := c.Meta.Config.ExtraConf[ProcessingType]
	var err error
	switch processing {
	case ConvertToGrayscale:
		err = convertImage(c.Meta, in, grayscaleSuffix, (*ImageCopy).Grayscale)
	default:
		err = convertImage(c.Meta, in, invertedSuffix, (*ImageCopy).Invert)
	}
	slog.Debug("imageconverter: done",
		"action", c.Action.String(), "processing_type", processing, "took", time.Since(start), "err", err)

	return err
}

// disposition returns stored with its filename set to name + "-" + suffix,
// before the extension. If stored is not a valid disposition, it is inline.
func disposition(stored header.Value, name s3types.Key, suffix string) header.Value {
	kind, params, err := mime.ParseMediaType(stored.String())
	if err != nil {
		kind, params = "inline", map[string]string{}
	}
	ext := path.Ext(string(name))
	params["filename"] = strings.TrimSuffix(string(name), ext) + "-" + suffix + ext

	return header.Value(mime.FormatMediaType(kind, params))
}

// convertImage changes the image of in with convert. A response that is not
// a whole object (status other than 200) or not a decodable image is left
// unchanged, with no Content-Disposition added. Only the filename of a
// converted image ends in "-" + suffix.
func convertImage(meta *obplugin.MsgMeta, in *http.Response, suffix string, convert func(*ImageCopy)) error {
	if in.StatusCode != http.StatusOK {
		return nil
	}
	raw, err := io.ReadAll(in.Body)
	_ = in.Body.Close() // not actionable: the body is read, or its read error is returned
	if err != nil {
		return errs.Wrap(err)
	}
	in.Body = io.NopCloser(bytes.NewReader(raw))
	in.ContentLength = int64(len(raw))
	img, err := NewImage(bytes.NewReader(raw))
	if err != nil {
		return nil //nolint:nilerr // not an image we can decode: send it as it is
	}
	convert(img)
	var out bytes.Buffer
	if err := img.Save(&out); err != nil {
		return err
	}
	in.Body = io.NopCloser(&out)
	// no length: the image is sent chunked. Its length differs from the one
	// HEAD reports for the stored object, and a client that sized the
	// download from HEAD reads a response of unknown length to its end.
	in.ContentLength = -1
	header.Del(in.Header, header.HContentLength)
	if etag := strings.Trim(header.GetFirst(in.Header, header.HETag).String(), `"`); etag != "" {
		header.Set(in.Header, header.HETag, header.Value(`"`+etag+etagSuffix+`"`))
	}
	// the converted image is made now: it is not the stored object
	header.Set(in.Header, header.HLastModified, header.Value(time.Now().UTC().Format(http.TimeFormat)))
	if meta.ObjectName != s3types.NoKey {
		header.Set(in.Header, header.HContentDisposition,
			disposition(header.GetFirst(in.Header, header.HContentDisposition), meta.ObjectName, suffix))
	}
	slog.Debug("imageconverter: image converted", "status", in.StatusCode, "in", len(raw), "out", out.Len())

	return nil
}
