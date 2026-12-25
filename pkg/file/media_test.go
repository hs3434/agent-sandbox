package file

import "testing"

func TestSniffImageSupported(t *testing.T) {
	cases := []struct {
		name string
		raw  []byte
		mime string
	}{
		{"png", append([]byte{0x89, 'P', 'N', 'G', '\r', '\n', 0x1a, '\n'}, make([]byte, 8)...), "image/png"},
		{"jpeg", []byte{0xFF, 0xD8, 0xFF, 0xE0, 0x00, 0x10}, "image/jpeg"},
		{"gif89a", []byte("GIF89a\x01\x00\x01\x00"), "image/gif"},
		{"gif87a", []byte("GIF87a\x01\x00\x01\x00"), "image/gif"},
		{"webp", []byte("RIFF\x10\x00\x00\x00WEBPVP8 "), "image/webp"},
	}
	for _, tc := range cases {
		mime, ok := SniffImage(tc.raw)
		if !ok || mime != tc.mime {
			t.Errorf("%s: SniffImage = %q ok=%v, want %q", tc.name, mime, ok, tc.mime)
		}
		if _, unsupported := SniffUnsupportedImage(tc.raw); unsupported {
			t.Errorf("%s: supported format also matched unsupported", tc.name)
		}
		if !IsImage(tc.raw) {
			t.Errorf("%s: IsImage = false", tc.name)
		}
	}
}

func TestSniffImageUnsupported(t *testing.T) {
	bmp := []byte{'B', 'M', 0x36, 0, 0, 0, 0, 0, 0, 0, 0x36, 0, 0, 0, 0x28, 0, 0, 0}
	heic := append([]byte{0, 0, 0, 0x18, 'f', 't', 'y', 'p', 'h', 'e', 'i', 'c', 0, 0, 0, 0}, []byte("mif1heic")...)
	avif := append([]byte{0, 0, 0, 0x18, 'f', 't', 'y', 'p', 'a', 'v', 'i', 'f', 0, 0, 0, 0}, []byte("mif1avif")...)
	cases := []struct {
		name string
		raw  []byte
		mime string
	}{
		{"bmp", bmp, "image/bmp"},
		{"tiff-le", []byte{'I', 'I', 0x2A, 0, 8, 0, 0, 0}, "image/tiff"},
		{"tiff-be", []byte{'M', 'M', 0, 0x2A, 0, 0, 0, 8}, "image/tiff"},
		{"heic", heic, "image/heic"},
		{"avif", avif, "image/avif"},
		{"ico", []byte{0, 0, 1, 0, 1, 0}, "image/x-icon"},
		{"psd", []byte("8BPS\x00\x01"), "image/vnd.adobe.photoshop"},
		{"jp2", []byte{0, 0, 0, 0x0C, 'j', 'P', ' ', ' ', 0x0D, 0x0A, 0x87, 0x0A}, "image/jp2"},
	}
	for _, tc := range cases {
		mime, ok := SniffUnsupportedImage(tc.raw)
		if !ok || mime != tc.mime {
			t.Errorf("%s: SniffUnsupportedImage = %q ok=%v, want %q", tc.name, mime, ok, tc.mime)
		}
		if _, supported := SniffImage(tc.raw); supported {
			t.Errorf("%s: unsupported format also matched supported", tc.name)
		}
		if !IsImage(tc.raw) {
			t.Errorf("%s: IsImage = false", tc.name)
		}
	}
}

func TestSniffImageNegative(t *testing.T) {
	// audio/video and random binary must stay outside image detection
	for _, raw := range [][]byte{
		nil,
		[]byte("plain text\n"),
		[]byte("RIFF\x24\x00\x00\x00WAVEfmt "),
		[]byte("OggS\x00\x02"),
		[]byte("ID3\x04\x00\x00"),
		[]byte{0xFF, 0xD8},
		[]byte{'B', 'M', 'x', 'y', 'z', 'a', 'b', 'c', 'd', 'e', 'f', 'g', 'h', 'i', 'j', 'k', 'l', 'm'},
		// mp4/isom video ftyp must NOT be claimed as an image
		append([]byte{0, 0, 0, 0x18, 'f', 't', 'y', 'p', 'i', 's', 'o', 'm', 0, 0, 0, 0}, []byte("mp41isom")...),
		// random binary with NULs
		{0x00, 0x01, 0x02, 0x03, 0x04},
	} {
		if mime, ok := SniffImage(raw); ok {
			t.Errorf("SniffImage(%x) = %q, want miss", raw, mime)
		}
		if mime, ok := SniffUnsupportedImage(raw); ok {
			t.Errorf("SniffUnsupportedImage(%x) = %q, want miss", raw, mime)
		}
		if IsImage(raw) {
			t.Errorf("IsImage(%x) = true, want false", raw)
		}
	}
}

func TestErrUnsupportedImageAdvice(t *testing.T) {
	err := ErrUnsupportedImage("image/bmp")
	if err == nil {
		t.Fatal("ErrUnsupportedImage(nil)")
	}
	msg := err.Error()
	for _, want := range []string{"image/bmp", "not supported", "PNG"} {
		if !contains(msg, want) {
			t.Errorf("advice %q missing %q", msg, want)
		}
	}
}

func contains(s, sub string) bool {
	for i := 0; i+len(sub) <= len(s); i++ {
		if s[i:i+len(sub)] == sub {
			return true
		}
	}
	return false
}
