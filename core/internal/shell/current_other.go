//go:build !windows

package shell

func current() Kind { return Bash }

func commandLine() string { return "" }
