package dre

import (
	"github.com/zorrozou/dre/internal/driver"
	"slices"

	"github.com/zorrozou/dre/pkg/fsdriver"
	"github.com/zorrozou/dre/pkg/usage"
)

// DriverInfo records what this particular engine can offer before any
// input is selected. Absent Features means no declaration is available.
type DriverInfo struct {
	// LiveDirectories describes the default inspector. Explicit methods
	// are discoverable independently and require a method selection.
	LiveDirectories      bool     `json:"live_directories,omitempty"`
	LiveDirectoryMethods []string `json:"live_directory_methods,omitempty"`

	InodeMap             bool               `json:"inode_map,omitempty"`
	InodeDetails         bool               `json:"inode_details,omitempty"`
	InodeInspection      bool               `json:"inode_inspection,omitempty"`
	ProbeBackups         bool               `json:"probe_backups,omitempty"`
	ProbeBlockFormats    []string           `json:"probe_block_formats,omitempty"`
	ProbeBlockSizes      []int64            `json:"probe_block_sizes,omitempty"`
	Methods              []string           `json:"methods,omitempty"`
	DirectoryFileHistory bool               `json:"directory_file_history,omitempty"`
	DirectoryHistory     bool               `json:"directory_history,omitempty"`
	DirectoryInspection  bool               `json:"directory_inspection,omitempty"`
	Allocation           bool               `json:"allocation"`
	AllocationHistory    bool               `json:"allocation_history"`
	Name                 string             `json:"name"`
	Version              string             `json:"version"`
	Kind                 string             `json:"kind"`
	Locate               bool               `json:"locate"`
	MultiDevice          bool               `json:"multi_device"`
	Features             *fsdriver.Features `json:"features,omitempty"`
}

func (e *Engine) Describe() ([]DriverInfo, error) {
	formats, systems, err := e.registry.Resolve(e.registry.Names())
	if err != nil {
		return nil, err
	}
	out := make([]DriverInfo, 0, len(formats)+len(systems))
	for _, carver := range formats {
		version := carver.Revision
		if version == "" {
			version = Algorithm
		}
		out = append(out, DriverInfo{Name: carver.Name, Version: version, Kind: "carver"})
	}
	for _, entry := range systems {
		info := DriverInfo{Name: entry.Spec.Name, Version: entry.Spec.Version, Kind: "filesystem"}
		_, info.ProbeBackups = entry.Driver.(fsdriver.BackupProber)
		info.ProbeBlockSizes, err = entry.BlockSizes()
		if err != nil {
			return nil, err
		}
		info.ProbeBlockFormats, err = entry.BlockFormats()
		if err != nil {
			return nil, err
		}
		info.Methods, err = entry.Methods()
		if err != nil {
			return nil, err
		}
		_, info.LiveDirectories = entry.Driver.(fsdriver.DirectoryParentInspector)
		for _, name := range info.Methods {
			// Individual methods can be unavailable without companions.
			candidate := []driver.Filesystem{entry}
			if _, err := driver.SelectMethods(candidate, []string{name}); err != nil {
				continue
			}
			inspector, ok := fsdriver.ForDirectoryInspection(candidate[0].Driver, true)
			if _, supported := inspector.(fsdriver.DirectoryParentInspector); ok && supported {
				info.LiveDirectoryMethods = append(info.LiveDirectoryMethods, name)
			}
		}
		_, info.DirectoryFileHistory = entry.Driver.(fsdriver.DirectoryFileHistorian)
		_, info.DirectoryHistory = entry.Driver.(fsdriver.DirectoryHistorian)
		_, info.DirectoryInspection = entry.Driver.(fsdriver.DirectoryInspector)
		if m, ok := entry.Driver.(fsdriver.InodeMapInspector); ok {
			info.InodeMap = m.SupportsInodeMap()
		}
		if d, ok := entry.Driver.(fsdriver.InodeDetailInspector); ok {
			info.InodeDetails = d.SupportsInodeDetails()
		}
		_, info.InodeInspection = entry.Driver.(fsdriver.InodeInspector)
		_, info.Allocation = entry.Driver.(usage.Provider)
		_, info.AllocationHistory = entry.Driver.(usage.Historian)
		_, info.Locate = entry.Driver.(fsdriver.Locator)
		_, info.MultiDevice = entry.Driver.(fsdriver.MultiDevice)
		if provider, ok := entry.Driver.(fsdriver.Describer); ok {
			features := provider.Features()
			features.Codecs = slices.Clone(features.Codecs)
			info.Features = &features
		}
		out = append(out, info)
	}
	return out, nil
}

// Describe returns declarations for the built-in registry only.
func Describe() ([]DriverInfo, error) { return defaultEngine().Describe() }
