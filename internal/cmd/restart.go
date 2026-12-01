package cmd

import (
	"context"
	"fmt"

	"github.com/dmoebius/tg-agent/internal/vm"
)

// Restart shuts the running VM down and starts it again, like stop followed
// by start. It fails if the VM is not running.
func Restart(ctx context.Context) error {
	m, err := setup(ctx)
	if err != nil {
		return err
	}
	st, err := m.State(ctx)
	if err != nil {
		return err
	}
	if st != vm.Running {
		return fmt.Errorf("VM is %s, not running; use `tg-agent start`", st)
	}
	// If /home waits to move to the data disk, the boot copies it, which
	// can take a while.
	moveHome := false
	if c, err := m.Connect(ctx, 0); err == nil {
		if l, err := c.HomeLayout(ctx); err == nil && l.Pending {
			moveHome = true
			fmt.Println("/home moves to the data disk during this boot; that takes the longer the bigger the workspace is.")
		}
	}
	fmt.Println("Shutting the VM down ...")
	if err := m.Stop(ctx); err != nil {
		return err
	}
	fmt.Println("VM stopped, starting it again ...")
	if err := boot(ctx, m, bootTimeout(moveHome)); err != nil {
		return err
	}
	fmt.Println("VM restarted.")
	if moveHome {
		c, err := m.Connect(ctx, 0)
		if err != nil {
			return err
		}
		return reportHomeMove(ctx, c)
	}
	return nil
}
