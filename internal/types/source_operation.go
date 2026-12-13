package types

import "context"

type sourceOperationKey struct{}

func WithSourceOperation(ctx context.Context, id string) context.Context {
	return context.WithValue(ctx, sourceOperationKey{}, id)
}

func SourceOperationID(ctx context.Context) (string, bool) {
	id, ok := ctx.Value(sourceOperationKey{}).(string)
	return id, ok && id != ""
}
