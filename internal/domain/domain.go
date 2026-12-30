// Package domain names the sole owner of a running process. An unset name
// is reserved for tests and offline utilities. HTTP input never selects it.
package domain

const (
	Platform   = "platform"
	Retail     = "retail"
	Enterprise = "enterprise"
	Relay      = "relay"
)

var owner string

func Current() string { return owner }

// Set is called once by a command before starting workers or serving requests.
func Set(name string) {
	switch name {
	case Platform, Retail, Enterprise, Relay:
	default:
		panic("unknown service")
	}
	if owner != "" {
		panic("service already selected")
	}
	owner = name
}
