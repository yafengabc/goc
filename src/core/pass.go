package core

import "fmt"

// Pass is one module transformation. Passes are intentionally small and
// independently testable; a pass must either leave the module valid or return
// an error without claiming success.
type Pass interface {
	Name() string
	Run(m *Module) error
}

// VerifyPass runs Module.Verify.
type VerifyPass struct{}

func (VerifyPass) Name() string        { return "verify" }
func (VerifyPass) Run(m *Module) error { return m.Verify() }

// PassManager runs a fixed list of passes in order.
type PassManager struct {
	Passes []Pass
}

func (pm *PassManager) Add(p Pass) {
	if p != nil {
		pm.Passes = append(pm.Passes, p)
	}
}

// Run executes all passes and verifies the module after each transformation.
func (pm *PassManager) Run(m *Module) error {
	if pm == nil {
		return nil
	}
	for _, p := range pm.Passes {
		if err := p.Run(m); err != nil {
			return fmt.Errorf("pass %s: %w", p.Name(), err)
		}
		if _, ok := p.(VerifyPass); !ok {
			if err := m.Verify(); err != nil {
				return fmt.Errorf("after pass %s: %w", p.Name(), err)
			}
		}
	}
	return nil
}

// Pipeline is a convenience for building a manager.
func Pipeline(passes ...Pass) *PassManager {
	pm := &PassManager{}
	for _, p := range passes {
		pm.Add(p)
	}
	return pm
}
