package httpclient

import (
	"errors"
	"io"
	"math"
	"net/http"
)

// NoRedirectClient copies base and returns redirect responses to the caller.
func NoRedirectClient(base *http.Client) *http.Client {
	client := *base
	client.CheckRedirect = func(*http.Request, []*http.Request) error { return http.ErrUseLastResponse }
	return &client
}

// ReadBounded reads at most limit+1 bytes from r for a nonnegative limit.
// It returns the bytes read, whether they exceed limit, and any read error.
func ReadBounded(r io.Reader, limit int64) ([]byte, bool, error) {
	if limit < math.MaxInt64 {
		r = io.LimitReader(r, limit+1)
	}
	data, err := io.ReadAll(r)
	return data, int64(len(data)) > limit, err
}

// MaxBytesBody limits a response body and reports tooLarge when a read exceeds
// the limit. The caller still owns closing the body.
func MaxBytesBody(body io.ReadCloser, limit int64, tooLarge error) io.ReadCloser {
	return maxBytesBody{ReadCloser: http.MaxBytesReader(nil, body, limit), tooLarge: tooLarge}
}

type maxBytesBody struct {
	io.ReadCloser
	tooLarge error
}

func (b maxBytesBody) Read(data []byte) (int, error) {
	n, err := b.ReadCloser.Read(data)
	if _, exceeded := errors.AsType[*http.MaxBytesError](err); exceeded {
		return n, b.tooLarge
	}
	return n, err
}
