package cli

import (
	"context"
	"encoding/json"
	"fmt"
	"os"
	"slices"
	"strings"

	"github.com/google/uuid"
	"golang.org/x/xerrors"
	"gopkg.in/yaml.v3"

	"github.com/coder/coder/v2/codersdk"
	"github.com/coder/serpent"
)

// workspaceParameterFlags are used by commands processing rich parameters and/or build options.
type workspaceParameterFlags struct {
	promptEphemeralParameters bool

	ephemeralParameters []string

	richParameterFile     string
	richParameters        []string
	richParameterDefaults []string

	promptRichParameters bool
	useParameterDefaults bool
}

// changedParameterValues returns the sorted names of parameters whose explicit
// value differs from the given build. Ephemeral values always count as changed
// because they do not carry over between builds.
func (wpf *workspaceParameterFlags) changedParameterValues(ctx context.Context, client *codersdk.Client, buildID uuid.UUID) ([]string, error) {
	if len(wpf.richParameters) == 0 && wpf.richParameterFile == "" && len(wpf.ephemeralParameters) == 0 {
		return nil, nil
	}

	explicit := map[string]string{}
	if wpf.richParameterFile != "" {
		var err error
		explicit, err = parseParameterMapFile(wpf.richParameterFile)
		if err != nil {
			return nil, xerrors.Errorf("can't parse parameter map file: %w", err)
		}
	}
	richParameters, err := asWorkspaceBuildParameters(wpf.richParameters)
	if err != nil {
		return nil, xerrors.Errorf("unable to parse rich parameters: %w", err)
	}
	for _, p := range richParameters {
		explicit[p.Name] = p.Value // --parameter takes precedence over the file
	}
	ephemeralParameters, err := asWorkspaceBuildParameters(wpf.ephemeralParameters)
	if err != nil {
		return nil, xerrors.Errorf("unable to parse ephemeral parameters: %w", err)
	}

	buildParameters, err := client.WorkspaceBuildParameters(ctx, buildID)
	if err != nil {
		return nil, xerrors.Errorf("get build parameters: %w", err)
	}

	var changed []string
	for name, value := range explicit {
		if current := findWorkspaceBuildParameter(name, buildParameters); current == nil || current.Value != value {
			changed = append(changed, name)
		}
	}
	for _, p := range ephemeralParameters {
		changed = append(changed, p.Name)
	}
	slices.Sort(changed)
	return slices.Compact(changed), nil
}

func (wpf *workspaceParameterFlags) allOptions() []serpent.Option {
	options := append(wpf.cliEphemeralParameters(), wpf.cliParameters()...)
	options = append(options, wpf.cliParameterDefaults()...)
	options = append(options, wpf.useParameterDefaultsOption())
	return append(options, wpf.alwaysPrompt())
}

func (wpf *workspaceParameterFlags) cliEphemeralParameters() []serpent.Option {
	return serpent.OptionSet{
		// Deprecated - replaced with ephemeral-parameter
		{
			Flag:        "build-option",
			Env:         "CODER_BUILD_OPTION",
			Description: `Build option value in the format "name=value".`,
			UseInstead:  []serpent.Option{{Flag: "ephemeral-parameter"}},
			Value:       serpent.StringArrayOf(&wpf.ephemeralParameters),
		},
		// Deprecated - replaced with prompt-ephemeral-parameters
		{
			Flag:        "build-options",
			Description: "Prompt for one-time build options defined with ephemeral parameters.",
			UseInstead:  []serpent.Option{{Flag: "prompt-ephemeral-parameters"}},
			Value:       serpent.BoolOf(&wpf.promptEphemeralParameters),
		},
		{
			Flag:        "ephemeral-parameter",
			Env:         "CODER_EPHEMERAL_PARAMETER",
			Description: `Set the value of ephemeral parameters defined in the template. The format is "name=value".`,
			Value:       serpent.StringArrayOf(&wpf.ephemeralParameters),
		},
		{
			Flag:        "prompt-ephemeral-parameters",
			Env:         "CODER_PROMPT_EPHEMERAL_PARAMETERS",
			Description: "Prompt to set values of ephemeral parameters defined in the template. If a value has been set via --ephemeral-parameter, it will not be prompted for.",
			Value:       serpent.BoolOf(&wpf.promptEphemeralParameters),
		},
	}
}

func (wpf *workspaceParameterFlags) cliParameters() []serpent.Option {
	return serpent.OptionSet{
		serpent.Option{
			Flag:        "parameter",
			Env:         "CODER_RICH_PARAMETER",
			Description: `Rich parameter value in the format "name=value".`,
			Value:       serpent.StringArrayOf(&wpf.richParameters),
		},
		serpent.Option{
			Flag:        "rich-parameter-file",
			Env:         "CODER_RICH_PARAMETER_FILE",
			Description: "Specify a file path with values for rich parameters defined in the template. The file should be in YAML format, containing key-value pairs for the parameters.",
			Value:       serpent.StringOf(&wpf.richParameterFile),
		},
	}
}

func (wpf *workspaceParameterFlags) cliParameterDefaults() []serpent.Option {
	return serpent.OptionSet{
		serpent.Option{
			Flag:        "parameter-default",
			Env:         "CODER_RICH_PARAMETER_DEFAULT",
			Description: `Rich parameter default values in the format "name=value".`,
			Value:       serpent.StringArrayOf(&wpf.richParameterDefaults),
		},
	}
}

func (wpf *workspaceParameterFlags) useParameterDefaultsOption() serpent.Option {
	return serpent.Option{
		Flag:        "use-parameter-defaults",
		Env:         "CODER_WORKSPACE_USE_PARAMETER_DEFAULTS",
		Description: "Automatically accept parameter defaults when no value is provided.",
		Value:       serpent.BoolOf(&wpf.useParameterDefaults),
	}
}

func (wpf *workspaceParameterFlags) alwaysPrompt() serpent.Option {
	return serpent.Option{
		Flag:        "always-prompt",
		Description: "Always prompt all parameters. Does not pull parameter values from existing workspace.",
		Value:       serpent.BoolOf(&wpf.promptRichParameters),
	}
}

func presetParameterAsWorkspaceBuildParameters(presetParameters []codersdk.PresetParameter) []codersdk.WorkspaceBuildParameter {
	var params []codersdk.WorkspaceBuildParameter
	for _, parameter := range presetParameters {
		params = append(params, codersdk.WorkspaceBuildParameter(parameter))
	}
	return params
}

func asWorkspaceBuildParameters(nameValuePairs []string) ([]codersdk.WorkspaceBuildParameter, error) {
	var params []codersdk.WorkspaceBuildParameter
	for _, nameValue := range nameValuePairs {
		split := strings.SplitN(nameValue, "=", 2)
		if len(split) < 2 {
			return nil, xerrors.Errorf("format key=value expected, but got %s", nameValue)
		}
		params = append(params, codersdk.WorkspaceBuildParameter{
			Name:  split[0],
			Value: split[1],
		})
	}
	return params, nil
}

func parseParameterMapFile(parameterFile string) (map[string]string, error) {
	parameterFileContents, err := os.ReadFile(parameterFile)
	if err != nil {
		return nil, err
	}

	mapStringInterface := make(map[string]interface{})
	err = yaml.Unmarshal(parameterFileContents, &mapStringInterface)
	if err != nil {
		return nil, err
	}

	parameterMap := map[string]string{}
	for k, v := range mapStringInterface {
		switch val := v.(type) {
		case string, bool, int:
			parameterMap[k] = fmt.Sprintf("%v", val)
		case []interface{}:
			b, err := json.Marshal(&val)
			if err != nil {
				return nil, err
			}
			parameterMap[k] = string(b)
		default:
			return nil, xerrors.Errorf("invalid parameter type: %T", v)
		}
	}
	return parameterMap, nil
}

// buildFlags contains options relating to troubleshooting provisioner jobs
// and setting the reason for the workspace build.
type buildFlags struct {
	provisionerLogDebug bool
	reason              string
}

func (bf *buildFlags) cliOptions() []serpent.Option {
	return []serpent.Option{
		{
			Flag: "provisioner-log-debug",
			Description: `Sets the provisioner log level to debug.
This will print additional information about the build process.
This is useful for troubleshooting build issues.`,
			Value:  serpent.BoolOf(&bf.provisionerLogDebug),
			Hidden: true,
		},
		{
			Flag:        "reason",
			Description: `Sets the reason for the workspace build (cli, vscode_connection, jetbrains_connection).`,
			Value: serpent.EnumOf(
				&bf.reason,
				string(codersdk.BuildReasonCLI),
				string(codersdk.BuildReasonVSCodeConnection),
				string(codersdk.BuildReasonJetbrainsConnection),
			),
			Default: string(codersdk.BuildReasonCLI),
			Hidden:  true,
		},
	}
}
