// Package nodeversion identifies the running Metis node build.
package nodeversion

import "runtime/debug"

type Info struct {
	Version  string
	Revision string
}

var Current = func() Info {
	info, _ := debug.ReadBuildInfo()
	return fromBuildInfo(info)
}()

func fromBuildInfo(info *debug.BuildInfo) Info {
	v := Info{Version: "dev"}
	if info == nil {
		return v
	}
	if tag := info.Main.Version; tag != "" && tag != "(devel)" {
		v.Version = tag
	}
	for _, setting := range info.Settings {
		if setting.Key == "vcs.revision" {
			v.Revision = setting.Value
			break
		}
	}
	return v
}

func (v Info) String() string {
	label := "metis-node " + v.Version
	if v.Revision != "" {
		label += " (commit " + v.Revision + ")"
	}
	return label
}
