shellwrapper provides a Go library that wraps Go's exec package for executing
shell commands in a mockable struct, allowing us to write integration tests for
go code interacting with the os via the shell.