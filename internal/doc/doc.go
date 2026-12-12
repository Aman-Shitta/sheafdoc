// Package doc renders uploaded PDFs and images into page PNGs.
package doc

import (
	"bytes"
	"context"
	"errors"
	"fmt"
	"image"
	_ "image/gif"
	_ "image/jpeg"
	"image/png"
	"os"
	"os/exec"
	"path/filepath"
	"regexp"
	"strconv"
	"strings"
	"time"

	_ "golang.org/x/image/bmp"
	"golang.org/x/image/draw"
	_ "golang.org/x/image/tiff"
	_ "golang.org/x/image/webp"
)

const maxPixels = 60_000_000 // guards against decompression bombs

var pagesRe = regexp.MustCompile(`(?m)^Pages:\s+(\d+)`)

func isPDF(b []byte) bool { return bytes.HasPrefix(b, []byte("%PDF-")) }

func withFile(b []byte, fn func(dir, path string) error) error {
	dir, err := os.MkdirTemp("", "paperlane-*")
	if err != nil {
		return err
	}
	defer os.RemoveAll(dir)
	p := filepath.Join(dir, "input.pdf")
	if err := os.WriteFile(p, b, 0o600); err != nil {
		return err
	}
	return fn(dir, p)
}

// PageCount validates the upload and reports how many pages it has.
func PageCount(ctx context.Context, b []byte) (n int, err error) {
	if !isPDF(b) {
		c, _, err := image.DecodeConfig(bytes.NewReader(b))
		if err != nil {
			return 0, errors.New("unsupported file: send a PDF, PNG, JPEG, WEBP, TIFF, BMP or GIF")
		}
		if c.Width*c.Height > maxPixels {
			return 0, errors.New("image is too large")
		}
		return 1, nil
	}
	err = withFile(b, func(_, p string) error {
		ctx, cancel := context.WithTimeout(ctx, 30*time.Second)
		defer cancel()
		out, err := exec.CommandContext(ctx, "pdfinfo", p).Output()
		if err != nil {
			return errors.New("could not read the PDF (is it damaged or password protected?)")
		}
		m := pagesRe.FindSubmatch(out)
		if m == nil {
			return errors.New("could not count PDF pages")
		}
		n, err = strconv.Atoi(string(m[1]))
		return err
	})
	return
}

// Render returns page (0-based) as a PNG whose longest side is at most maxSide.
func Render(ctx context.Context, b []byte, page, maxSide int) (out []byte, w, h int, err error) {
	if isPDF(b) {
		err = withFile(b, func(dir, p string) error {
			ctx, cancel := context.WithTimeout(ctx, 90*time.Second)
			defer cancel()
			n, prefix := strconv.Itoa(page+1), filepath.Join(dir, "page")
			cmd := exec.CommandContext(ctx, "pdftoppm", "-f", n, "-l", n, "-singlefile", "-png", "-scale-to", strconv.Itoa(maxSide), p, prefix)
			if msg, err := cmd.CombinedOutput(); err != nil {
				return fmt.Errorf("rendering page %d failed: %.200s", page, msg)
			}
			if out, err = os.ReadFile(prefix + ".png"); err != nil {
				return err
			}
			c, err := png.DecodeConfig(bytes.NewReader(out))
			w, h = c.Width, c.Height
			return err
		})
		return
	}
	c, _, err := image.DecodeConfig(bytes.NewReader(b))
	if err != nil || c.Width*c.Height > maxPixels {
		return nil, 0, 0, errors.New("unsupported or oversized image")
	}
	src, _, err := image.Decode(bytes.NewReader(b))
	if err != nil {
		return nil, 0, 0, err
	}
	w, h = src.Bounds().Dx(), src.Bounds().Dy()
	if m := max(w, h); m > maxSide {
		w, h = max(1, w*maxSide/m), max(1, h*maxSide/m)
	}
	// Composite on white so transparent scans stay readable.
	dst := image.NewRGBA(image.Rect(0, 0, w, h))
	draw.Draw(dst, dst.Bounds(), image.White, image.Point{}, draw.Src)
	draw.CatmullRom.Scale(dst, dst.Bounds(), src, src.Bounds(), draw.Over, nil)
	var buf bytes.Buffer
	if err := png.Encode(&buf, dst); err != nil {
		return nil, 0, 0, err
	}
	return buf.Bytes(), w, h, nil
}

// SelectPages applies a 0-based range such as "0,2-4" and a page cap.
func SelectPages(spec string, total, maxPages int) ([]int, error) {
	out := []int{}
	if strings.TrimSpace(spec) == "" {
		for i := 0; i < total; i++ {
			out = append(out, i)
		}
	} else {
		seen := map[int]bool{}
		for _, part := range strings.Split(spec, ",") {
			lo, hi, isRange := strings.Cut(strings.TrimSpace(part), "-")
			a, err := strconv.Atoi(lo)
			z := a
			if err == nil && isRange {
				z, err = strconv.Atoi(hi)
			}
			if err != nil || a < 0 || z < a || a >= total {
				return nil, fmt.Errorf("invalid page_range %q for a %d page document (pages start at 0)", spec, total)
			}
			for i := a; i <= min(z, total-1); i++ {
				if !seen[i] {
					seen[i] = true
					out = append(out, i)
				}
			}
		}
	}
	if maxPages > 0 && len(out) > maxPages {
		out = out[:maxPages]
	}
	return out, nil
}
