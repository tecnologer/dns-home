package web

import (
	"bytes"
	"crypto/sha256"
	"encoding/hex"
	"errors"
	"fmt"
	"hash/fnv"
	"image"
	"image/color"
	_ "image/gif"  // register the GIF decoder for uploads
	_ "image/jpeg" // register the JPEG decoder for uploads
	"image/png"
	"io"
	"net/http"
	"os"
	"path/filepath"
	"regexp"
	"slices"
	"strings"

	"github.com/tecnologer/dns-home/internal/i18n"
)

const (
	maxUploadBytes = 2 << 20
	maxImageSide   = 4096
	iconSide       = 128
	maxSamples     = 8 // per axis, per output pixel
	hueCount       = 8
)

// uploadRe matches the file names saveUpload creates: a content hash plus .png.
var uploadRe = regexp.MustCompile(`^[0-9a-f]{32}\.png$`)

const errImage = i18n.MessageError("icon must be a PNG, JPEG or GIF image of at most 2 MB")

// iconOption is one choice in the icon picker.
type iconOption struct {
	Name, Label string
}

// builtinIcons lists the icons in static/icons.svg, sorted by label.
func builtinIcons() []iconOption {
	return []iconOption{
		{"printer3d", "3D printer"},
		{"camera", "Camera"},
		{"gamepad", "Console"},
		{"desktop", "Desktop"},
		{"laptop", "Laptop"},
		{"chip", "Other"},
		{"phone", "Phone"},
		{"printer", "Printer"},
		{"router", "Router"},
		{"server", "Server / NAS"},
		{"bulb", "Smart home"},
		{"speaker", "Speaker"},
		{"surveillance-camera", "Surveillance camera"},
		{"tablet", "Tablet"},
		{"tv", "TV"},
		{"wifi-repeater", "Wi-Fi repeater"},
	}
}

// iconLabel names an icon choice for the picker button.
func iconLabel(icon string) string {
	for _, opt := range builtinIcons() {
		if opt.Name == icon {
			return opt.Label
		}
	}

	if uploadRe.MatchString(icon) {
		return "Image"
	}

	return "Letter"
}

func isBuiltinIcon(name string) bool {
	return slices.ContainsFunc(builtinIcons(), func(opt iconOption) bool { return opt.Name == name })
}

// hue picks a stable color slot for a device's initial avatar.
func hue(name string) int {
	sum := fnv.New32a()
	_, _ = sum.Write([]byte(name))

	return int(sum.Sum32() % hueCount)
}

// initial returns the first character of name, upper-cased, for the avatar.
func initial(name string) string {
	for _, char := range name {
		return strings.ToUpper(string(char))
	}

	return "?"
}

// submittedIcon returns the icon a device form chose: a new upload if a file was sent,
// otherwise the picked option, which must be "", a built-in icon or an existing upload.
func (web *Web) submittedIcon(req *http.Request) (string, error) {
	file, _, err := req.FormFile("icon_file")
	if err == nil {
		defer func() { _ = file.Close() }()

		return web.saveUpload(file)
	}

	icon := req.PostFormValue("icon")

	switch {
	case icon == "" || isBuiltinIcon(icon):
		return icon, nil
	case uploadRe.MatchString(icon):
		_, err := os.Stat(filepath.Join(web.iconDir, icon))
		if err == nil {
			return icon, nil
		}
	}

	return "", errors.New(i18n.T("unknown icon"))
}

// saveUpload decodes an uploaded image, fits it in a transparent square, scales it to iconSide and saves it
// as PNG. Re-encoding means only pixels we produced are ever served back.
func (web *Web) saveUpload(file io.Reader) (string, error) {
	img, err := decodeUpload(file)
	if err != nil {
		return "", err
	}

	var out bytes.Buffer

	err = png.Encode(&out, squareThumb(img))
	if err != nil {
		return "", fmt.Errorf(i18n.T("encoding icon: %w"), err)
	}

	sum := sha256.Sum256(out.Bytes())
	name := hex.EncodeToString(sum[:16]) + ".png"

	err = os.MkdirAll(web.iconDir, 0o700)
	if err != nil {
		return "", fmt.Errorf(i18n.T("creating icon dir: %w"), err)
	}

	err = os.WriteFile(filepath.Join(web.iconDir, name), out.Bytes(), 0o600)
	if err != nil {
		return "", fmt.Errorf(i18n.T("saving icon: %w"), err)
	}

	return name, nil
}

// decodeUpload reads an image of at most maxUploadBytes and maxImageSide pixels a side. The size is
// checked from the header before decoding, so a small file can't make us allocate a huge image.
func decodeUpload(file io.Reader) (image.Image, error) {
	data, err := io.ReadAll(io.LimitReader(file, maxUploadBytes+1))
	if err != nil || len(data) > maxUploadBytes {
		return nil, errImage
	}

	cfg, _, err := image.DecodeConfig(bytes.NewReader(data))
	if err != nil || cfg.Width > maxImageSide || cfg.Height > maxImageSide {
		return nil, errImage
	}

	img, _, err := image.Decode(bytes.NewReader(data))
	if err != nil {
		return nil, errImage
	}

	return img, nil
}

// squareThumb fits img, centered and uncropped, in a transparent iconSide square, so logos
// keep their edges. It box-filters the image down.
// ponytail: samples at most maxSamples² source pixels per output pixel, plenty for a 40px avatar.
func squareThumb(img image.Image) *image.NRGBA {
	bounds := img.Bounds()
	side := max(bounds.Dx(), bounds.Dy())
	left := bounds.Min.X + (bounds.Dx()-side)/2 // negative margin on the short axis is padding
	top := bounds.Min.Y + (bounds.Dy()-side)/2
	out := image.NewNRGBA(image.Rect(0, 0, iconSide, iconSide))
	step := max(1, side/iconSide/maxSamples)

	for dstY := range iconSide {
		for dstX := range iconSide {
			x0, x1 := left+dstX*side/iconSide, left+max((dstX+1)*side/iconSide, dstX*side/iconSide+1)
			y0, y1 := top+dstY*side/iconSide, top+max((dstY+1)*side/iconSide, dstY*side/iconSide+1)

			area := image.Rect(x0, y0, x1, y1).Intersect(bounds)
			if !area.Empty() {
				out.Set(dstX, dstY, average(img, area, step))
			}
		}
	}

	return out
}

func average(img image.Image, area image.Rectangle, step int) color.NRGBA64 {
	var red, green, blue, alpha, count uint64

	for y := area.Min.Y; y < area.Max.Y; y += step {
		for x := area.Min.X; x < area.Max.X; x += step {
			pr, pg, pb, pa := img.At(x, y).RGBA()
			red, green, blue, alpha = red+uint64(pr), green+uint64(pg), blue+uint64(pb), alpha+uint64(pa)
			count++
		}
	}

	if alpha == 0 {
		return color.NRGBA64{}
	}

	// RGBA() is alpha-premultiplied; un-premultiply for NRGBA.
	unmul := func(sum uint64) uint16 { return uint16(sum * 0xffff / alpha) } //nolint:gosec // sum <= alpha

	return color.NRGBA64{R: unmul(red), G: unmul(green), B: unmul(blue), A: uint16(alpha / count)} //nolint:gosec // mean of uint16s
}

// serveIcon sends an uploaded icon. Only names saveUpload creates are accepted.
func (web *Web) serveIcon(writer http.ResponseWriter, req *http.Request) {
	name := req.PathValue("file")
	if !uploadRe.MatchString(name) {
		http.NotFound(writer, req)
		return
	}

	writer.Header().Set("Content-Type", "image/png")
	writer.Header().Set("Cache-Control", "private, max-age=31536000, immutable") // content-addressed
	http.ServeFile(writer, req, filepath.Join(web.iconDir, name))
}

// pruneIcons removes uploaded icons no device uses any more, including uploads from failed saves.
func (web *Web) pruneIcons() {
	entries, err := os.ReadDir(web.iconDir)
	if err != nil {
		return
	}

	used := map[string]bool{}
	for _, dev := range web.store.Snapshot().Devices {
		used[dev.Icon] = true
	}

	for _, entry := range entries {
		if uploadRe.MatchString(entry.Name()) && !used[entry.Name()] {
			_ = os.Remove(filepath.Join(web.iconDir, entry.Name()))
		}
	}
}

// iconKind says how a device icon renders: "upload", "builtin" or "initial".
func iconKind(icon string) string {
	switch {
	case uploadRe.MatchString(icon):
		return "upload"
	case isBuiltinIcon(icon):
		return "builtin"
	default:
		return "initial"
	}
}
