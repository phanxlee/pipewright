package gitauth

import "context"

type insecureSkipTLSKey struct{}

// WithInsecureSkipTLS marks an outbound Git HTTP(S) operation to skip TLS
// certificate verification. It is only set from a persisted per-repository
// opt-in; all other Git traffic keeps strict verification.
func WithInsecureSkipTLS(ctx context.Context, skip bool) context.Context {
	return context.WithValue(ctx, insecureSkipTLSKey{}, skip)
}

// InsecureSkipTLS reports whether the context explicitly opted out of TLS
// certificate verification for Git HTTPS operations.
func InsecureSkipTLS(ctx context.Context) bool {
	if ctx == nil {
		return false
	}
	skip, _ := ctx.Value(insecureSkipTLSKey{}).(bool)
	return skip
}
