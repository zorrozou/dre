package contracts

// QCOW2Options names pre-authorized parent images in child-to-root order.
// Only supplied images may be used. An unbound on-disk parent is unknown.
type QCOW2Options struct {
	Parents []BackingImage `json:"parents,omitempty"`
}

// BackingImage binds an already authorized input to an independently
// verified backing version. SHA256 covers the stored bytes of that input,
// prior to interpreting its guest sectors. No paths are interpreted.
type BackingImage struct {
	ID     string `json:"id"`
	Format string `json:"format"`
	SHA256 string `json:"sha256"`
}

// ImageAssembly records the exact active maps used for guest-address lookup.
// Each layer is listed in the authorized order starting at the tip.
type ImageAssembly struct {
	View   string       `json:"view"`
	Layers []ImageLayer `json:"layers"`
}
type ImageLayer struct {
	Input          string `json:"input"`
	Format         string `json:"format"`
	Version        uint32 `json:"version,omitempty"`
	Cluster        int64  `json:"cluster,omitempty"`
	Length         int64  `json:"length"`
	Backing        bool   `json:"backing,omitempty"`
	Unbound        bool   `json:"unbound,omitempty"`
	TablesSHA256   string `json:"tables_sha256,omitempty"`
	VerifiedSHA256 string `json:"verified_sha256,omitempty"`
}
