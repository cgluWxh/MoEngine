package main

import "errors"

func runDev([]string) error {
	return errors.New("moe dev does not run on Windows; use WSL")
}
