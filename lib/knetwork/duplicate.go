package knetwork

import (
	"fmt"
	"net"
)

// DuplicateListener returns a new listener backed by a duplicate of listener's
// file descriptor. Closing the returned listener does not close listener, and
// closing listener does not close the returned listener.
func DuplicateListener(listener net.Listener) (net.Listener, error) {
	fileSource, ok := listener.(FileListener)
	if !ok {
		return nil, fmt.Errorf("listener %T cannot be duplicated", listener)
	}
	file, err := fileSource.File()
	if err != nil {
		return nil, err
	}
	defer file.Close()
	duplicate, err := net.FileListener(file)
	if err != nil {
		return nil, err
	}
	return duplicate, nil
}
