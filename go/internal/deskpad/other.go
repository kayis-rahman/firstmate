//go:build !(darwin && cgo)

package deskpad

import "errors"

var errUnsupported = errors.New("deskpad guard needs macOS with cgo")

func Displays() ([]Display, error)        { return nil, errUnsupported }
func Windows() ([]Window, error)          { return nil, errUnsupported }
func Trusted() bool                       { return false }
func Move(Window, float64, float64) error { return errUnsupported }
func Ancestry(int) []string               { return nil }
