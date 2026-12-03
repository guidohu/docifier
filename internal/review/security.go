package review

import (
	"net/http"
	"strings"
)

// maxAPIBody bounds the body of any API request. The API takes small JSON
// documents only (settings, a filename, a folder to browse); nothing near
// this size. The one exception is adding documents (see maxBodyFor).
const maxAPIBody = 1 << 20

// maxBodyFor returns the bound on the body of a request to path.
func maxBodyFor(path string) int64 {
	if path == uploadPath {
		return maxUploadBytes
	}
	return maxAPIBody
}

// contentSecurityPolicy is sent with the UI's pages. The built SPA loads
// only its own script and stylesheet; Vue sets inline styles through the
// CSSOM, which 'unsafe-inline' for styles keeps working. PDFs are shown in
// same-origin iframes (frame-src falls back to default-src 'self').
const contentSecurityPolicy = "default-src 'self'; script-src 'self'; style-src 'self' 'unsafe-inline'; " +
	"img-src 'self' data: blob:; object-src 'none'; base-uri 'none'; form-action 'self'; frame-ancestors 'self'"

// secure wraps the whole handler with protections that apply to every
// request:
//   - cross-site request forgery: state-changing requests (anything but GET,
//     HEAD and OPTIONS) from another origin are refused, judged by the
//     browser's Sec-Fetch-Site header, or Origin against Host for older
//     browsers. SameSite=Lax on the session cookie alone does not cover
//     other sites of the same registrable domain (other ports or
//     subdomains), or JSON sent as a text/plain form.
//   - headers that keep browsers from sniffing content types, leaking URLs
//     in the Referer, or framing the UI on another site (clickjacking);
//   - API responses hold private data and must not be cached by default;
//   - a bound on request bodies (larger for adding documents).
func secure(next http.Handler) http.Handler {
	h := http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		hdr := w.Header()
		hdr.Set("X-Content-Type-Options", "nosniff")
		hdr.Set("Referrer-Policy", "same-origin")
		hdr.Set("X-Frame-Options", "SAMEORIGIN")
		hdr.Set("Cross-Origin-Opener-Policy", "same-origin")
		if strings.HasPrefix(r.URL.Path, "/api/") || strings.HasPrefix(r.URL.Path, "/thumbnail/") {
			// Handlers that may be cached (thumbnails) set their own.
			hdr.Set("Cache-Control", "no-store")
			if r.Body != nil {
				r.Body = http.MaxBytesReader(w, r.Body, maxBodyFor(r.URL.Path))
			}
		}
		next.ServeHTTP(w, r)
	})
	return http.NewCrossOriginProtection().Handler(h)
}
