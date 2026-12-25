package file

import (
	"bytes"
	"encoding/binary"
	"errors"
	"fmt"
)

// DefaultMediaMaxBytes is the contract default for inline MCP images
// (file_read image content blocks). Context cost is why this sits below
// MaxFileBytes: base64 inflates 4/3 and the media block lands in the model
// prompt. limits.media_max_bytes overrides it.
const DefaultMediaMaxBytes = 8 * 1024 * 1024

// ErrBinary is the D-08 refusal for binaries that are neither text nor a
// recognized image. Audio/video and every other binary keep this refusal —
// the first image release is deliberately image-only.
var ErrBinary = errors.New("binary file: file_read is text-only for non-image binaries (bound: single file < 10MB); use shell_exec with base64/tar for other binary content")

// ErrUnsupportedImage is the bounded advice for an image whose signature we
// recognize but whose format is outside the supported set. The tool does not
// transcode: the agent converts it (ImageMagick/ffmpeg/platform tooling) and
// reads the PNG/JPEG/WebP result.
func ErrUnsupportedImage(mime string) error {
	return fmt.Errorf("image format %s is not supported by file_read (supported: image/png, image/jpeg, image/gif, image/webp) — convert it to PNG, JPEG or WebP first", mime)
}

// SniffImage identifies the supported raster formats by magic bytes (never
// extension — a mislabeled file still gets the honest block type). The set is
// the lowest common denominator of the mainstream agent runtimes/providers:
// PNG/JPEG/GIF/WebP.
func SniffImage(raw []byte) (mime string, ok bool) {
	switch {
	case len(raw) >= 8 && bytes.HasPrefix(raw, []byte{0x89, 'P', 'N', 'G', '\r', '\n', 0x1a, '\n'}):
		return "image/png", true
	case len(raw) >= 3 && bytes.HasPrefix(raw, []byte{0xFF, 0xD8, 0xFF}):
		return "image/jpeg", true
	case len(raw) >= 6 && (bytes.HasPrefix(raw, []byte("GIF87a")) || bytes.HasPrefix(raw, []byte("GIF89a"))):
		return "image/gif", true
	case len(raw) >= 12 && bytes.HasPrefix(raw, []byte("RIFF")) && bytes.Equal(raw[8:12], []byte("WEBP")):
		return "image/webp", true
	}
	return "", false
}

// SniffUnsupportedImage recognizes common image formats that are deliberately
// outside the supported set. It exists only to answer with actionable advice
// instead of the generic D-08 refusal — the bytes never become an MCP image
// block and are never transcoded here.
func SniffUnsupportedImage(raw []byte) (mime string, ok bool) {
	switch {
	case isBMP(raw):
		return "image/bmp", true
	case isTIFF(raw):
		return "image/tiff", true
	case isISOImage(raw):
		return isoImageMIME(raw), true
	case len(raw) >= 4 && (bytes.HasPrefix(raw, []byte{0x00, 0x00, 0x01, 0x00}) || bytes.HasPrefix(raw, []byte{0x00, 0x00, 0x02, 0x00})):
		return "image/x-icon", true
	case len(raw) >= 4 && bytes.HasPrefix(raw, []byte("8BPS")):
		return "image/vnd.adobe.photoshop", true
	case isJPEG2000(raw):
		return "image/jp2", true
	}
	return "", false
}

// IsImage reports whether raw carries any recognized image signature
// (supported or known-but-unsupported). Backends use it to let image bytes
// cross the raw-read path; the tool layer then decides supported vs advice.
func IsImage(raw []byte) bool {
	if _, ok := SniffImage(raw); ok {
		return true
	}
	_, ok := SniffUnsupportedImage(raw)
	return ok
}

func isBMP(raw []byte) bool {
	if len(raw) < 18 || raw[0] != 'B' || raw[1] != 'M' {
		return false
	}
	// DIB header size at offset 14: OS/2 12, BITMAPV4/V5 and the common
	// 40-byte header family. The extra field keeps a random "BM..." binary
	// from being mistaken for an image.
	size := binary.LittleEndian.Uint32(raw[14:18])
	switch size {
	case 12, 40, 52, 56, 64, 108, 124:
		return true
	}
	return false
}

func isTIFF(raw []byte) bool {
	return len(raw) >= 4 && (bytes.HasPrefix(raw, []byte{'I', 'I', 0x2A, 0x00}) ||
		bytes.HasPrefix(raw, []byte{'M', 'M', 0x00, 0x2A}) ||
		bytes.HasPrefix(raw, []byte{'I', 'I', 0x2B, 0x00}) || // BigTIFF
		bytes.HasPrefix(raw, []byte{'M', 'M', 0x00, 0x2B}))
}

// isISOImage matches the ISO-BMFF image brands only (never mp4/isom video).
func isISOImage(raw []byte) bool {
	if len(raw) < 12 || !bytes.Equal(raw[4:8], []byte("ftyp")) {
		return false
	}
	return isoImageMIME(raw) != ""
}

func isoImageMIME(raw []byte) string {
	if len(raw) < 12 || !bytes.Equal(raw[4:8], []byte("ftyp")) {
		return ""
	}
	brands := [][]byte{raw[8:12]}
	for i := 16; i+4 <= len(raw); i += 4 {
		brands = append(brands, raw[i:i+4])
	}
	// Prefer the specific codec brand over the generic mif1/msf1 container.
	for _, b := range brands {
		switch string(b) {
		case "avif", "avis":
			return "image/avif"
		case "heic", "heix", "hevc", "hevx":
			return "image/heic"
		}
	}
	for _, b := range brands {
		switch string(b) {
		case "heif", "mif1", "msf1":
			return "image/heif"
		}
	}
	return ""
}

func isJPEG2000(raw []byte) bool {
	return len(raw) >= 12 && (bytes.HasPrefix(raw, []byte{0x00, 0x00, 0x00, 0x0C, 'j', 'P', ' ', ' ', 0x0D, 0x0A, 0x87, 0x0A}) ||
		(len(raw) >= 4 && raw[0] == 0xFF && raw[1] == 0x4F && raw[2] == 0xFF && raw[3] == 0x51))
}
