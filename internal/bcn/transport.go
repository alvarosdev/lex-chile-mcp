package bcn

import (
	"bytes"
	"compress/gzip"
	"io"
	"net/http"
	"strings"
)

// notFoundMarker is the text of the API answer for a norm that does not exist.
const notFoundMarker = "no se encuentra en nuestra Base de Datos"

// maxErrorBody bounds how much of an error answer is inspected.
const maxErrorBody = 16 << 10

// notFoundTransport turns the "norm does not exist" answer, which the API
// sends as HTTP 500, into a 404. The retry policy and the circuit breaker see
// the status only, so without this a wrong id is retried and counts as an
// outage, and an outage looks like a wrong id.
type notFoundTransport struct {
	base http.RoundTripper
}

func (t notFoundTransport) RoundTrip(req *http.Request) (*http.Response, error) {
	resp, err := t.base.RoundTrip(req)
	if err != nil || resp.StatusCode != http.StatusInternalServerError {
		return resp, err
	}
	head, _ := io.ReadAll(io.LimitReader(resp.Body, maxErrorBody))
	resp.Body = struct {
		io.Reader
		io.Closer
	}{io.MultiReader(bytes.NewReader(head), resp.Body), resp.Body}
	if strings.Contains(plainText(head, resp.Header.Get("Content-Encoding")), notFoundMarker) {
		resp.StatusCode = http.StatusNotFound
		resp.Status = "404 Not Found"
	}
	return resp, nil
}

func plainText(body []byte, encoding string) string {
	if !strings.EqualFold(encoding, "gzip") {
		return string(body)
	}
	zr, err := gzip.NewReader(bytes.NewReader(body))
	if err != nil {
		return ""
	}
	text, _ := io.ReadAll(io.LimitReader(zr, maxErrorBody))
	return string(text)
}
