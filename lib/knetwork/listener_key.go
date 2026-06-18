package knetwork

import "net"

// ListenerBindIsEphemeral reports whether bind asks the kernel to allocate the
// port when used as a TCP listen address. Empty listen addresses, empty ports,
// and port 0 are ephemeral. Host-only strings are not valid TCP listen
// addresses, and are treated as non-ephemeral; callers that support optional
// ports should normalize the address before calling this function.
func ListenerBindIsEphemeral(bind string) bool {
	if bind == "" {
		return true
	}
	_, port, err := net.SplitHostPort(bind)
	return err == nil && (port == "" || port == "0")
}

// ListenerKey returns a stable key for deciding whether a listener can be
// reused across configuration updates.
//
// Fixed-port listeners are keyed only by bind address, so renaming a listener
// does not require closing and reopening the socket. Port 0 listeners are keyed
// by name and bind address, so two ephemeral listeners do not collide and a
// named listener can keep its kernel-assigned port across live updates.
func ListenerKey(name, bind string) string {
	if ListenerBindIsEphemeral(bind) {
		return "ephemeral:" + name + " " + bind
	}
	return "bind:" + bind
}
