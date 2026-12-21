//go:build ignore

package os

import "errors"

// Process describes an operating-system process. The standalone runtime has
// no process-launch service, so process operations report ErrUnsupported.
type Process struct{ Pid int }

func (p *Process) Kill() error { return errors.ErrUnsupported }

func (p *Process) Release() error { return errors.ErrUnsupported }

func (p *Process) Wait() (*ProcessState, error) { return nil, errors.ErrUnsupported }

func (p *Process) Signal(sig Signal) error { return errors.ErrUnsupported }

func FindProcess(pid int) (*Process, error) { return nil, errors.ErrUnsupported }
