package tool

import (
	"context"

	"github.com/eomecon/silphium/internal/dbtool"
	"github.com/eomecon/silphium/internal/ocr/delegate"
)

func dbSpec() Spec {
	return Spec{
		Name:    "db",
		Summary: "数据库查询：按 CMDB database CI 列出目标与执行单条语句（只读直通，写/破坏需人工审批）",
		Run: func(ctx context.Context, args []string, streams Streams) error {
			return dbtool.Run(ctx, args, dbtool.Streams{In: streams.In, Out: streams.Out, Err: streams.Err})
		},
	}
}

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
