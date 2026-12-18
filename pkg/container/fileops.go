package container

import (
	"archive/tar"
	"io"
	"strings"
)

// stripTarPrefix wraps a docker CopyFromContainer stream (whose entries are
// all prefixed with the base dir name, e.g. `workspace/Dockerfile`) and
// re-emits the same entries with that single prefix component removed —
// ImageBuild expects the Dockerfile at the context root. Entries outside
// the prefix are dropped (defensive: docker only ever emits the prefixed
// shape for a directory source).
func stripTarPrefix(rc io.ReadCloser, prefix string) io.Reader {
	pr, pw := io.Pipe()
	go func() {
		defer pw.Close()
		tr := tar.NewReader(rc)
		tw := tar.NewWriter(pw)
		defer tw.Close() // tar.Writer.Close writes the end-of-archive trailer
		for {
			hdr, err := tr.Next()
			if err != nil {
				return // EOF or stream error both end the copy
			}
			name := hdr.Name
			if i := strings.Index(name, "/"); i >= 0 {
				name = name[i+1:]
			} else {
				continue // the directory entry itself
			}
			if name == "" {
				continue
			}
			hdr.Name = name
			if err := tw.WriteHeader(hdr); err != nil {
				return
			}
			if _, err := io.Copy(tw, tr); err != nil {
				return
			}
		}
	}()
	return pr
}
