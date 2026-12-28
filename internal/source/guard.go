package source

import (
	"runtime"

	c "github.com/zorrozou/dre/internal/contracts"
)

// BlockSupported reports the compiled host backend, not permissions or
// availability of a particular device.
func BlockSupported() bool {
	return runtime.GOOS == "linux" && (runtime.GOARCH == "amd64" || runtime.GOARCH == "arm64")
}

type placement struct {
	digest                         string
	work, workID, output, outputID string
}

func (s *Set) BindPlacement(p c.PlanSpec) error {
	raw := false
	for _, id := range s.order {
		if s.files[id].id.Block != (c.BlockIdentity{}) {
			raw = true
			break
		}
	}
	if raw != (p.Placement != "") {
		return c.ErrGrant
	}
	if !raw {
		return nil
	}
	s.placement = &placement{p.Placement, p.Request.Work, p.WorkObject, p.Request.Output, p.OutputObject}
	return s.Check()
}

func (s *Set) checkPlacement() error {
	p := s.placement
	if p == nil {
		return nil
	}
	verify := func(path, want string) bool {
		abs, key, e := Directory(path)
		return e == nil && abs == path && key == want
	}
	if !verify(p.work, p.workID) || p.output != "" && !verify(p.output, p.outputID) {
		return c.ErrIdentity
	}
	all := make([]c.Origin, 0, len(s.order))
	for _, id := range s.order {
		all = append(all, s.files[id].id)
	}
	actual, e := BlockPlacement(all, p.work, p.output)
	if e != nil {
		return e
	}
	if actual != p.digest {
		return c.ErrIdentity
	}
	return nil
}
