//go:build !nosqlite

package main

import (
	"context"
	"net/http"
)

func (a *benchmarkAPI) request(ctx context.Context, client *http.Client, method, path string, body []byte, status int) ([]byte, http.Header, error) {
	response, err := a.measuredRequest(ctx, client, method, path, body, status, nil)
	return response.body, response.header, err
}
