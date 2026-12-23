//go:build linux

package state

import (
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"strconv"
	"syscall"
)

// HoldReservation takes the lock that marks reservation seq of repository id
// as alive, and returns the open lock file. The lock is held while that file
// is open in this process or in any process it is handed to (the git commit
// that makes the commit, with its editor and hooks); the kernel drops it when
// they have all exited, so a crash can never leave a reservation looking
// alive, and a reused process ID cannot either.
func (s *Store) HoldReservation(id string, seq int64) (*os.File, error) {
	path, err := s.reservationPath(id, seq)
	if err != nil {
		return nil, err
	}
	if err := os.MkdirAll(filepath.Dir(path), dirMode); err != nil {
		return nil, fmt.Errorf("create %s: %w", filepath.Dir(path), err)
	}
	f, err := os.OpenFile(path, os.O_CREATE|os.O_RDWR, fileMode)
	if err != nil {
		return nil, fmt.Errorf("open reservation lock %s: %w", path, err)
	}
	if err := syscall.Flock(int(f.Fd()), syscall.LOCK_EX|syscall.LOCK_NB); err != nil {
		f.Close()
		return nil, fmt.Errorf("lock reservation %s: %w", path, err)
	}
	return f, nil
}

// ReservationAlive reports whether reservation seq's lock is held. known is
// false when it has no lock file (a reservation from before locks were used,
// which is judged by its process ID instead). A reservation found dead has
// its lock file removed.
func (s *Store) ReservationAlive(id string, seq int64) (alive, known bool) {
	path, err := s.reservationPath(id, seq)
	if err != nil {
		return false, false
	}
	f, err := os.OpenFile(path, os.O_RDWR, 0)
	if err != nil {
		return false, false
	}
	defer f.Close()
	if err := syscall.Flock(int(f.Fd()), syscall.LOCK_EX|syscall.LOCK_NB); err != nil {
		return errors.Is(err, syscall.EWOULDBLOCK), true
	}
	os.Remove(path)
	return false, true
}

// DropReservation releases a reservation lock held by this process (after
// the processes it was handed to have exited) and removes its file.
func (s *Store) DropReservation(id string, seq int64, f *os.File) {
	if f != nil {
		f.Close()
	}
	if path, err := s.reservationPath(id, seq); err == nil {
		os.Remove(path)
	}
}

func (s *Store) reservationPath(id string, seq int64) (string, error) {
	rel, err := repoFile(id, filepath.Join("reservations", strconv.FormatInt(seq, 10)+".lock"))
	if err != nil {
		return "", err
	}
	return filepath.Join(s.dir, rel), nil
}
