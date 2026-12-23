//go:build !linux

package state

import (
	"errors"
	"os"
)

func (s *Store) HoldReservation(string, int64) (*os.File, error) {
	return nil, errors.New("reservation locks are only supported on Linux")
}

func (s *Store) ReservationAlive(string, int64) (alive, known bool) { return false, false }

func (s *Store) DropReservation(string, int64, *os.File) {}
