//go:build !linux

package serviceconfig

import "errors"

func reexec(args, env []string) error {
	return errors.New("service manager restart required")
}
