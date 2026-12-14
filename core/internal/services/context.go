package services

import (
	"context"
	"net/http"
)

func withTrusted(ctx context.Context, headers map[string]string) context.Context {
	return context.WithValue(ctx, trustedKey{}, headers)
}

func trusted(r *http.Request) map[string]string {
	headers, _ := r.Context().Value(trustedKey{}).(map[string]string)
	return headers
}
