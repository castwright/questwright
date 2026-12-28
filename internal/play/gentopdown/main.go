//go:build browser

// Command gentopdown draws the top-down view's placeholder art: the sheets and
// the manifest that says where each sprite is. It runs the scripts here in a
// headless Chrome, so it's behind the browser tag like the browser tests. Real art (#20)
// replaces its output, not the client.
//
//	go run -tags browser ./gentopdown static/topdown
package main

import (
	"bytes"
	"context"
	"encoding/base64"
	"encoding/json"
	"fmt"
	"image"
	"image/color"
	"image/png"
	"log"
	"os"
	"path/filepath"
	"strings"
	"time"

	_ "embed"

	"github.com/chromedp/chromedp"
)

// art is the world and what's in it; heroes is the parts heroes are made of,
// and mounts is what they ride.
var (
	//go:embed art.js
	art string
	//go:embed heroes.js
	heroes string
	//go:embed mounts.js
	mounts string
)

func main() {
	if len(os.Args) != 2 {
		log.Fatal("usage: gentopdown <dir>")
	}
	if err := run(os.Args[1]); err != nil {
		log.Fatal(err)
	}
}

func run(dir string) error {
	ctx, cancel := context.WithTimeout(context.Background(), time.Minute)
	defer cancel()
	ctx, stop := chromedp.NewContext(ctx)
	defer stop()
	out, err := chromedp.Run(ctx, chromedp.Evaluate[string]("(() => {"+art+heroes+mounts+"\nreturn sheet(); })()"))
	if err != nil {
		return err
	}
	var made struct {
		Images   map[string]string
		Manifest any
	}
	if err := json.Unmarshal([]byte(out), &made); err != nil {
		return err
	}
	for name, url := range made.Images {
		raw, err := base64.StdEncoding.DecodeString(strings.TrimPrefix(url, "data:image/png;base64,"))
		if err != nil {
			return fmt.Errorf("%s: %w", name, err)
		}
		img, err := png.Decode(bytes.NewReader(raw))
		if err != nil {
			return fmt.Errorf("%s: %w", name, err)
		}
		var buf bytes.Buffer
		enc := png.Encoder{CompressionLevel: png.BestCompression}
		if err := enc.Encode(&buf, indexed(img)); err != nil {
			return fmt.Errorf("%s: %w", name, err)
		}
		if err := os.WriteFile(filepath.Join(dir, name), buf.Bytes(), 0o644); err != nil {
			return err
		}
	}
	blob, err := json.MarshalIndent(made.Manifest, "", " ")
	if err != nil {
		return err
	}
	return os.WriteFile(filepath.Join(dir, "manifest.json"), append(blob, '\n'), 0o644)
}

// indexed returns img with a palette, which packs far smaller, if it has few
// enough colors to need nothing else.
func indexed(img image.Image) image.Image {
	b := img.Bounds()
	at := map[color.NRGBA]uint8{}
	var pal color.Palette
	out := image.NewPaletted(b, nil)
	for y := b.Min.Y; y < b.Max.Y; y++ {
		for x := b.Min.X; x < b.Max.X; x++ {
			c := color.NRGBAModel.Convert(img.At(x, y)).(color.NRGBA)
			i, ok := at[c]
			if !ok {
				if len(pal) == 256 {
					return img
				}
				i = uint8(len(pal))
				at[c] = i
				pal = append(pal, c)
			}
			out.SetColorIndex(x, y, i)
		}
	}
	out.Palette = pal
	return out
}
