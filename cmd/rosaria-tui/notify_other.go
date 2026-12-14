//go:build !linux && !darwin

package main

func sendOSNotification(_, _ string) {}
