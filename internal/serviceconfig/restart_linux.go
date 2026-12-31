package serviceconfig

import "syscall"

func reexec(args, env []string) error {
	return syscall.Exec("/proc/self/exe", args, env)
}
