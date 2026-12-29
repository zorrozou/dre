// Command buildprobe verifies the format, statically declared library
// imports and Go build metadata of DRE binaries built on the lab host.
// Its input is a trusted build output, never a recovered file.
package main

import (
	"debug/buildinfo"
	"debug/elf"
	"debug/macho"
	"debug/pe"
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"slices"
	"strings"
)

const module = "github.com/zorrozou/dre"

type result struct {
	Target    string
	Toolchain string
	Format    string
	Imports   []string
}

func main() {
	if len(os.Args) != 3 {
		fmt.Fprintln(os.Stderr, "usage: buildprobe GOOS/GOARCH FILE")
		os.Exit(2)
	}
	v, e := inspect(os.Args[1], os.Args[2])
	if e != nil {
		fmt.Fprintln(os.Stderr, e)
		os.Exit(1)
	}
	if json.NewEncoder(os.Stdout).Encode(v) != nil {
		os.Exit(1)
	}
}

func inspect(target, path string) (result, error) {
	out := result{Target: target, Imports: []string{}}
	b, e := buildinfo.ReadFile(path)
	if e != nil {
		return out, e
	}
	if b.Path != module+"/cmd/dre" || b.Main.Path != module || b.Main.Replace != nil || len(b.Deps) != 0 {
		return out, errors.New("unexpected entry point or module dependencies")
	}
	out.Toolchain = b.GoVersion
	settings := make(map[string]string)
	for _, s := range b.Settings {
		if strings.HasPrefix(s.Key, "vcs") {
			return out, errors.New("unexpected checkout metadata")
		}
		settings[s.Key] = s.Value
	}
	if settings["GOOS"]+"/"+settings["GOARCH"] != target || settings["CGO_ENABLED"] != "0" || settings["-trimpath"] != "true" {
		return out, errors.New("target, cgo or trimpath")
	}
	switch settings["GOOS"] {
	case "linux":
		f, e := elf.Open(path)
		if e != nil {
			return out, e
		}
		defer f.Close()
		want := map[string]elf.Machine{"amd64": elf.EM_X86_64, "arm64": elf.EM_AARCH64}
		if want[settings["GOARCH"]] != f.Machine || f.Class != elf.ELFCLASS64 || f.Type != elf.ET_EXEC {
			return out, errors.New("ELF architecture or image type")
		}
		for _, p := range f.Progs {
			if p.Type == elf.PT_INTERP {
				return out, errors.New("unexpected ELF interpreter")
			}
		}
		out.Format = "ELF64"
		out.Imports, e = f.ImportedLibraries()
		if e != nil {
			return out, e
		}
	case "darwin":
		f, e := macho.Open(path)
		if e != nil {
			return out, e
		}
		defer f.Close()
		want := map[string]macho.Cpu{"amd64": macho.CpuAmd64, "arm64": macho.CpuArm64}
		if want[settings["GOARCH"]] != f.Cpu || f.Magic != macho.Magic64 || f.Type != macho.TypeExec {
			return out, errors.New("Mach-O architecture or image type")
		}
		out.Format = "Mach-O"
		out.Imports, e = f.ImportedLibraries()
		if e != nil {
			return out, e
		}
	case "windows":
		f, e := pe.Open(path)
		if e != nil {
			return out, e
		}
		defer f.Close()
		_, ok := f.OptionalHeader.(*pe.OptionalHeader64)
		if !ok || settings["GOARCH"] != "amd64" || f.Machine != pe.IMAGE_FILE_MACHINE_AMD64 || f.Characteristics&pe.IMAGE_FILE_DLL != 0 {
			return out, errors.New("PE architecture or image type")
		}
		out.Format = "PE32+"
		// debug/pe.ImportedLibraries is a stub on some Go releases.
		syms, e := f.ImportedSymbols()
		if e != nil {
			return out, e
		}
		for _, s := range syms {
			name, lib, valid := strings.Cut(s, ":")
			if !valid || name == "" || lib == "" {
				return out, errors.New("unresolved PE import")
			}
			out.Imports = append(out.Imports, strings.ToLower(lib))
		}
	default:
		return out, errors.New("unknown OS")
	}
	slices.Sort(out.Imports)
	out.Imports = slices.Compact(out.Imports)
	if out.Imports == nil {
		out.Imports = []string{}
	}
	return out, nil
}
