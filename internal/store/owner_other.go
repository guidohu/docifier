//go:build !unix

package store

func ownerOf(string) string { return "" }
