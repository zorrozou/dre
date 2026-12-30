package job

import (
	"reflect"
	"strings"

	c "github.com/zorrozou/dre/internal/contracts"
	"github.com/zorrozou/dre/internal/layout/graph"
	"github.com/zorrozou/dre/internal/policy"
)

func (st *State) validCapture() bool {
	p := st.Plan
	requested := p.Request.VerifyCapture
	if requested != strings.Contains(p.Algorithm, c.CaptureVersion) {
		return false
	}
	expected, n, err := graph.CaptureManifest(p.Request)
	if err != nil || !reflect.DeepEqual(st.Report.CaptureMatches, expected) {
		return false
	}
	if !requested {
		return true
	}
	read := st.Report.Summary.ReadBytes
	return read >= n && (p.Request.Budget.ReadBytes == 0 || read <= p.Request.Budget.ReadBytes) && policy.BoundPlan(p, c.Grant{PlanID: p.ID})
}
