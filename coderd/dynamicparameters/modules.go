package dynamicparameters

import (
	"encoding/json"
	"io/fs"
	"strings"
)

// missingModules reports whether the renderer's filesystem lacks files for a
// module the cached plan declares.
//
// Remotely sourced modules reach the renderer only through the cached module
// archive, which can be absent, can hold only the lock file, or can omit modules
// that exceeded the archive size limit. Locally sourced modules travel in the
// template archive. So when the plan declares any remote module, every declared
// module must have a modules.json entry whose directory exists.
//
// A false result is not proof that the render is complete: it is also false
// when the plan is absent or unreadable, and preview's own module_not_loaded
// diagnostic still applies.
func missingModules(fsys fs.FS, cachedPlan []byte) bool {
	var plan struct {
		Configuration struct {
			RootModule struct {
				ModuleCalls map[string]planModuleCall `json:"module_calls"`
			} `json:"root_module"`
		} `json:"configuration"`
	}
	if len(cachedPlan) == 0 || json.Unmarshal(cachedPlan, &plan) != nil {
		return false
	}

	calls := make(map[string]string)
	collectModuleCalls("", plan.Configuration.RootModule.ModuleCalls, calls)
	remote := false
	for _, source := range calls {
		// Local sources start with ./ or ../, and Terraform also accepts the
		// Windows separator. The plan reports the source as written.
		if !isLocalModuleSource(source) {
			remote = true
			break
		}
	}
	if !remote {
		return false
	}

	content, err := fs.ReadFile(fsys, ".terraform/modules/modules.json")
	if err != nil {
		return true
	}
	var manifest struct {
		Modules []struct {
			Key string `json:"Key"`
			Dir string `json:"Dir"`
		} `json:"Modules"`
	}
	if err := json.Unmarshal(content, &manifest); err != nil {
		return true
	}
	dirs := make(map[string]string, len(manifest.Modules))
	for _, m := range manifest.Modules {
		dirs[m.Key] = strings.ReplaceAll(m.Dir, `\`, "/")
	}

	for key := range calls {
		dir, ok := dirs[key]
		if !ok {
			return true
		}
		if _, err := fs.Stat(fsys, dir); err != nil {
			return true
		}
	}
	return false
}

func isLocalModuleSource(source string) bool {
	for _, prefix := range []string{"./", "../", `.\`, `..\`} {
		if strings.HasPrefix(source, prefix) {
			return true
		}
	}
	return false
}

// planModuleCall is the subset of a `terraform show -json` module call needed
// to walk the module tree.
type planModuleCall struct {
	Source string `json:"source"`
	Module struct {
		ModuleCalls map[string]planModuleCall `json:"module_calls"`
	} `json:"module"`
}

// collectModuleCalls records each call's source under its modules.json key,
// which joins nested call names with dots.
func collectModuleCalls(prefix string, calls map[string]planModuleCall, out map[string]string) {
	for name, call := range calls {
		key := prefix + name
		out[key] = call.Source
		collectModuleCalls(key+".", call.Module.ModuleCalls, out)
	}
}
