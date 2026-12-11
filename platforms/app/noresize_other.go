//go:build !windows && !vauthandroid

package main

import "vwebview"

// noResize — растягивание гасят Min и OnResize окна (main.go); подкласс краёв нужен только Windows.
func noResize(*vwebview.App, *vwebview.Window) {}
