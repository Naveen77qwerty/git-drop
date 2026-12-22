//go:build !linux

package state

import (
	"context"
	"errors"
)

func acquireLock(context.Context, string) (func(), error) {
	return nil, errors.New("state locking is only supported on Linux")
}
