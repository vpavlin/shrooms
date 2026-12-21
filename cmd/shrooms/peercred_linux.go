//go:build linux

package main

import "syscall"

func readPeerCred(fd int) (*peerCred, error) {
	u, err := syscall.GetsockoptUcred(fd, syscall.SOL_SOCKET, syscall.SO_PEERCRED)
	if err != nil {
		return nil, err
	}
	return &peerCred{Uid: u.Uid}, nil
}
