// Package connectx adapts the API layer to Connect, which serves the gRPC,
// gRPC-Web and Connect (HTTP/JSON) protocols from one handler.
package connectx

import (
	"context"
	"errors"
	"log/slog"

	"connectrpc.com/connect"

	"github.com/lstellway/foundations/platform/errs"
)

var connectCodes = map[errs.Code]connect.Code{
	errs.Internal:           connect.CodeInternal,
	errs.InvalidArgument:    connect.CodeInvalidArgument,
	errs.NotFound:           connect.CodeNotFound,
	errs.AlreadyExists:      connect.CodeAlreadyExists,
	errs.FailedPrecondition: connect.CodeFailedPrecondition,
	errs.Aborted:            connect.CodeAborted,
	errs.PermissionDenied:   connect.CodePermissionDenied,
	errs.Unauthenticated:    connect.CodeUnauthenticated,
	errs.Canceled:           connect.CodeCanceled,
	errs.DeadlineExceeded:   connect.CodeDeadlineExceeded,
	errs.ResourceExhausted:  connect.CodeResourceExhausted,
}

// ErrorInterceptor converts errors returned by the API layer into Connect
// errors. Internal errors are logged and replaced with a generic message.
func ErrorInterceptor() connect.Interceptor {
	return connect.UnaryInterceptorFunc(func(next connect.UnaryFunc) connect.UnaryFunc {
		return func(ctx context.Context, req connect.AnyRequest) (connect.AnyResponse, error) {
			resp, err := next(ctx, req)
			if err != nil {
				return nil, toConnect(ctx, req.Spec().Procedure, err)
			}
			return resp, nil
		}
	})
}

func toConnect(ctx context.Context, procedure string, err error) error {
	if ce := new(connect.Error); errors.As(err, &ce) {
		return err
	}
	code, msg := errs.Public(err)
	if code == errs.Internal {
		slog.ErrorContext(ctx, "internal error", "procedure", procedure, "error", err)
	}
	return connect.NewError(connectCodes[code], errors.New(msg))
}
