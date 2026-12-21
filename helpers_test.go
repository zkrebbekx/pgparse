package pgparse

import . "github.com/smartystreets/goconvey/convey"

// as returns v as a T. It fails the current Convey block when v is not a T.
func as[T any](v any) T {
	t, ok := v.(T)
	So(ok, ShouldBeTrue)
	return t
}
