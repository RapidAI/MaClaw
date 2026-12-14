package guiapp

// ExecutionHandle represents a running remote execution instance.
type ExecutionHandle interface {
	PID() int
	Write(data []byte) error
	Interrupt() error
	Kill() error
	Output() <-chan []byte
	Exit() <-chan PTYExit
	Close() error
}
