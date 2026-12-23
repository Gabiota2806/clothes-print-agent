//go:build !linux && !darwin && !windows

package instance

type noopGuard struct{}

func acquire(_ string) (Guard, error) {
	return noopGuard{}, nil
}

func (noopGuard) Close() error {
	return nil
}
