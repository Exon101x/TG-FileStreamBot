package httpx

import (
	"context"

	"github.com/gin-gonic/gin"
)

type ginHandler = gin.HandlerFunc

type clientIPContextKey struct{}

func contextWithClientIP(ctx context.Context, ip string) context.Context {
	return context.WithValue(ctx, clientIPContextKey{}, ip)
}

// ClientIPFromGoContext returns the resolved client IP stored in ctx.
func ClientIPFromGoContext(ctx context.Context) string {
	if ctx == nil {
		return ""
	}
	ip, _ := ctx.Value(clientIPContextKey{}).(string)
	return ip
}
