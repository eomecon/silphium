package tool

import (
	"context"

	"github.com/eomecon/silphium/internal/ocr/delegate"
)

func ocrSpec() Spec {
	return Spec{
		Name:    "ocr",
		Summary: "代码审查：diff 边界预览、工作区快照隔离与规则匹配",
		Run: func(ctx context.Context, args []string, streams Streams) error {
			return delegate.Run(ctx, args, delegate.Streams{
				In:  streams.In,
				Out: streams.Out,
				Err: streams.Err,
			})
		},
	}
}
