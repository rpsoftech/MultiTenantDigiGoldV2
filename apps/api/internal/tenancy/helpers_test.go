package tenancy_test

import "errors"

func asPg[T any](err error, target *T) bool { return errors.As(err, target) }
