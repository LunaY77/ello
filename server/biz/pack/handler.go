package pack

import (
	"context"

	"github.com/cloudwego/hertz/pkg/app"
)

// RunJSON binds a request DTO via Bind, executes fn, and writes either a
// canonical RFC 9457 error response or a 200 OK JSON response.
func RunJSON[Req, Resp any](
	ctx context.Context,
	c *app.RequestContext,
	fn func(context.Context, *app.RequestContext, *Req) (Resp, error),
) {
	var req Req
	if err := Bind(c, &req); err != nil {
		ErrorContext(ctx, c, err)
		return
	}
	resp, err := fn(ctx, c, &req)
	if err != nil {
		ErrorContext(ctx, c, err)
		return
	}
	OK(c, resp)
}

// RunCreated binds a request DTO via Bind, executes fn, and writes either a
// canonical RFC 9457 error response or a 201 Created JSON response.
func RunCreated[Req, Resp any](
	ctx context.Context,
	c *app.RequestContext,
	fn func(context.Context, *app.RequestContext, *Req) (Resp, error),
) {
	var req Req
	if err := Bind(c, &req); err != nil {
		ErrorContext(ctx, c, err)
		return
	}
	resp, err := fn(ctx, c, &req)
	if err != nil {
		ErrorContext(ctx, c, err)
		return
	}
	Created(c, resp)
}

// RunJSONPatch binds a request DTO via BindPatch (retaining top-level JSON key
// presence for explicit-null and partial-update semantics), executes fn, and
// writes either a canonical RFC 9457 error response or a 200 OK JSON response.
func RunJSONPatch[Req, Resp any](
	ctx context.Context,
	c *app.RequestContext,
	fn func(context.Context, *app.RequestContext, *Req, FieldSet) (Resp, error),
) {
	var req Req
	fields, err := BindPatch(c, &req)
	if err != nil {
		ErrorContext(ctx, c, err)
		return
	}
	resp, err := fn(ctx, c, &req, fields)
	if err != nil {
		ErrorContext(ctx, c, err)
		return
	}
	OK(c, resp)
}

// RunOptional binds a request DTO via BindOptional (permitting empty or literal
// null JSON bodies alongside path/query/header parameters), executes fn, and
// writes either a canonical RFC 9457 error response or a 200 OK JSON response.
func RunOptional[Req, Resp any](
	ctx context.Context,
	c *app.RequestContext,
	fn func(context.Context, *app.RequestContext, *Req, FieldSet) (Resp, error),
) {
	var req Req
	fields, err := BindOptional(c, &req)
	if err != nil {
		ErrorContext(ctx, c, err)
		return
	}
	resp, err := fn(ctx, c, &req, fields)
	if err != nil {
		ErrorContext(ctx, c, err)
		return
	}
	OK(c, resp)
}

// RunVoid binds a request DTO via Bind, executes fn, and writes either a
// canonical RFC 9457 error response or a 204 No Content response.
func RunVoid[Req any](
	ctx context.Context,
	c *app.RequestContext,
	fn func(context.Context, *app.RequestContext, *Req) error,
) {
	var req Req
	if err := Bind(c, &req); err != nil {
		ErrorContext(ctx, c, err)
		return
	}
	if err := fn(ctx, c, &req); err != nil {
		ErrorContext(ctx, c, err)
		return
	}
	NoContent(c)
}

// RunNoBody executes fn without binding a request DTO and writes either a
// canonical RFC 9457 error response or a 200 OK JSON response.
func RunNoBody[Resp any](
	ctx context.Context,
	c *app.RequestContext,
	fn func(context.Context, *app.RequestContext) (Resp, error),
) {
	resp, err := fn(ctx, c)
	if err != nil {
		ErrorContext(ctx, c, err)
		return
	}
	OK(c, resp)
}
