package main

import (
	"errors"
	"fmt"
	"net"
	"syscall"
)

func main() {
	ln, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		panic(err)
	}
	_, err = net.Listen("tcp", ln.Addr().String())
	var errno syscall.Errno
	if errors.As(err, &errno) {
		fmt.Println("errno:", uintptr(errno), "syscall.EADDRINUSE:", uintptr(syscall.EADDRINUSE))
	} else {
		fmt.Println("no errno in chain:", err)
	}
	fmt.Println("is EADDRINUSE:", errors.Is(err, syscall.EADDRINUSE))
}
