package native

import (
	"io"
	"net/http"
	"os"
	"strconv"

	"bqtrain/internal/browse"
)

// Buffer to a private file first. A truncated or oversize response must not
// turn into a successful browser download or replace an existing local file.
func (s *Service) savePublicLink(w http.ResponseWriter, r *http.Request, m M) (any, error) {
	if !s.owner() || s.member != nil || location(r.Context()).Remote || r.Context().Value(limitedRemoteKey{}) == true ||
		r.Method != "POST" ||
		m["confirmed"] != true {
		return nil, noAccess
	}
	file, e := os.CreateTemp(s.root, ".link-*")
	if e != nil {
		return nil, e
	}
	defer os.Remove(file.Name())
	defer file.Close()
	n, e := browse.DownloadLink(r.Context(), str(m, "url"), file)
	if e != nil {
		return nil, e
	}
	if !s.owner() {
		return nil, noAccess
	}
	if _, e = file.Seek(0, io.SeekStart); e != nil {
		return nil, e
	}
	w.Header().Set("Content-Type", "application/octet-stream")
	w.Header().Set("Content-Disposition", `attachment; filename="download"`)
	w.Header().Set("Content-Length", strconv.FormatInt(n, 10))
	w.Header().Set("X-Content-Type-Options", "nosniff")
	w.Header().Set("Content-Security-Policy", "sandbox; default-src 'none'")
	w.Header().Set("Cache-Control", "no-store")
	_, _ = io.Copy(w, file)
	return nil, sent
}
