//go:build !windows

package main

type cmdFlags struct {
	install, uninstall, status, service, agent bool
	result                                     string
}

func platformCommand(string, cmdFlags) bool { return false }

func waitSingleInstance() func() { return func() {} }
