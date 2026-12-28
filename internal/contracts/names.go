package contracts

const PortableNamesVersion = "+portable-names/1"

func (q Request) ValidNameScope() bool {
	return q.PortableNames && !q.ListOnly && q.RawBlockSize == 0 && !q.InspectMD && !q.InspectLVM && !q.LayoutOnly && !q.FindVolumes && !q.InspectDirectories && !q.InspectAllocation.Valid() && !q.ProbeBackups && len(q.ProbeBlockSizes) == 0
}
