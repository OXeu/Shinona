package httpserver

import (
	"iter"
	"net/http"
)

// UnwrapResponseWriter returns the innermost response writer.
func UnwrapResponseWriter(w http.ResponseWriter) http.ResponseWriter {
	for writer := range responseWriters(w) {
		w = writer
	}
	return w
}

func responseWriters(w http.ResponseWriter) iter.Seq[http.ResponseWriter] {
	return func(yield func(http.ResponseWriter) bool) {
		for yield(w) {
			wrapper, ok := w.(interface{ Unwrap() http.ResponseWriter })
			if !ok {
				break
			}
			w = wrapper.Unwrap()
		}
	}
}
