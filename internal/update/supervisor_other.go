//go:build !linux

package update

import "errors"

func Supervise([]string) error { return errors.New("Docker updates require Linux") }

func RunStack(args []string) error { return errors.New("stack updates require Linux") }
