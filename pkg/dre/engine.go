package dre

import (
	"context"

	"github.com/zorrozou/dre/internal/driver"
	"github.com/zorrozou/dre/internal/engine"
	"github.com/zorrozou/dre/internal/fs/btrfs"
	"github.com/zorrozou/dre/internal/fs/cramfs"
	"github.com/zorrozou/dre/internal/fs/erofs"
	"github.com/zorrozou/dre/internal/fs/ext4"
	"github.com/zorrozou/dre/internal/fs/f2fs"
	"github.com/zorrozou/dre/internal/fs/fat"
	"github.com/zorrozou/dre/internal/fs/hfsplus"
	"github.com/zorrozou/dre/internal/fs/iso9660"
	"github.com/zorrozou/dre/internal/fs/jffs2"
	"github.com/zorrozou/dre/internal/fs/ntfs"
	"github.com/zorrozou/dre/internal/fs/overlay"
	"github.com/zorrozou/dre/internal/fs/romfs"
	"github.com/zorrozou/dre/internal/fs/squashfs"
	"github.com/zorrozou/dre/internal/fs/udf"
	"github.com/zorrozou/dre/internal/fs/xfs"
	"github.com/zorrozou/dre/internal/policy"
	"github.com/zorrozou/dre/pkg/fsdriver"
)

// Engine is an isolated collection of trusted, statically linked drivers.
// Add-ons only run when explicitly selected in Request.Drivers.
type Engine struct{ registry driver.Registry }

// New adds filesystem drivers to the built-in set. Names cannot be shadowed.
func New(add ...fsdriver.Driver) (*Engine, error) {
	reg, err := driver.New(append(builtins(), add...)...)
	if err != nil {
		return nil, err
	}
	return &Engine{registry: reg}, nil
}
func builtins() []fsdriver.Driver {
	return []fsdriver.Driver{btrfs.Driver{}, cramfs.Driver{}, erofs.Driver{}, ext4.Driver{}, f2fs.Driver{}, fat.ExFAT{}, fat.Driver{}, hfsplus.Driver{}, iso9660.Driver{}, jffs2.Driver{}, ntfs.Driver{}, overlay.Driver{}, romfs.Driver{}, squashfs.Driver{}, udf.Driver{}, xfs.Driver{}}
}
func defaultEngine() *Engine {
	e, err := New()
	if err != nil {
		panic(err)
	}
	return e
}
func (e *Engine) Drivers() []string                { return e.registry.Names() }
func (e *Engine) Plan(q Request) (PlanSpec, error) { return policy.PlanWith(e.registry, q) }
func (e *Engine) Run(ctx context.Context, p PlanSpec, g Grant) (Report, error) {
	return engine.RunWith(e.registry, ctx, p, g, false, nil)
}
func (e *Engine) Resume(ctx context.Context, p PlanSpec, g Grant) (Report, error) {
	return engine.RunWith(e.registry, ctx, p, g, true, nil)
}
