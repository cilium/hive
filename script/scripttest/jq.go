// Copyright 2026 The Cilium Authors. All rights reserved.
// Use of this source code is governed by a BSD-style
// license that can be found in the LICENSE file.

package scripttest

import (
	"bytes"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"math/big"
	"os"
	"strings"

	"github.com/cilium/hive/script"
	"github.com/itchyny/gojq"
	"github.com/spf13/pflag"
	"go.yaml.in/yaml/v3"
)

func jqCommand(yamlOutput bool) script.Cmd {
	name, defaultFormat, otherFormat := "jq", "json", "yaml"
	if yamlOutput {
		name, defaultFormat, otherFormat = "yq", "yaml", "json"
	}
	outputFormat := strings.ToUpper(defaultFormat)
	return script.Command(
		script.CmdUsage{
			Summary: "evaluate a jq filter and write " + outputFormat,
			Args:    "'filter' [file|stdout]",
			Detail: []string{
				"Examples:",
				"  " + name + " '.metadata.name' input." + defaultFormat,
				"  " + name + " -r '.metadata.name' input." + defaultFormat,
				"  " + name + " -o result." + defaultFormat + " '.items | length' input." + defaultFormat,
				"  " + name + " -i '.metadata.labels.app = \"demo\"' input." + defaultFormat,
				"  " + name + " -s '[.[] | .metadata.name]' input." + defaultFormat,
				"  " + name + " -f " + otherFormat + " '.' input." + otherFormat,
				"  " + name + " '.metadata.name' stdout",
				"  " + name + " -e 'any(.items[]; .enabled)'",
				"",
				"Input defaults to the previous command's stdout buffer.",
				"You can also select the buffer explicitly with stdout.",
				"Use -f to select the input format independently.",
				"By default, results are written to stdout as " + outputFormat + ".",
				"The -i flag requires a file and cannot be combined with -o.",
				"With -e, output is still written before reporting failure.",
				"Use error(\"message\") in a filter to fail an assertion.",
			},
			Flags: func(fs *pflag.FlagSet) {
				fs.BoolP("exit-status", "e", false, "Fail if the last result is false or null, or if there are no results")
				fs.StringP("input-format", "f", defaultFormat, "Input format (json or yaml)")
				fs.BoolP("inplace", "i", false, "Write results back to the input file")
				fs.StringP("output", "o", "", "Write results to this file")
				rawHelp := "Write string results without quotes"
				if yamlOutput {
					rawHelp = "Write string results as plain text"
				}
				fs.BoolP("raw", "r", false, rawHelp)
				fs.BoolP("slurp", "s", false, "Combine all inputs into an array")
			},
		},
		func(s *script.State, args ...string) (script.WaitFunc, error) {
			if len(args) < 1 || len(args) > 2 {
				return nil, script.ErrUsage
			}
			exitStatus, err := s.Flags.GetBool("exit-status")
			if err != nil {
				return nil, err
			}
			inputFormat, err := s.Flags.GetString("input-format")
			if err != nil {
				return nil, err
			}
			if inputFormat != "json" && inputFormat != "yaml" {
				return nil, fmt.Errorf("%s: invalid input format %q (want json or yaml)", name, inputFormat)
			}
			inplace, err := s.Flags.GetBool("inplace")
			if err != nil {
				return nil, err
			}
			output, err := s.Flags.GetString("output")
			if err != nil {
				return nil, err
			}
			raw, err := s.Flags.GetBool("raw")
			if err != nil {
				return nil, err
			}
			slurp, err := s.Flags.GetBool("slurp")
			if err != nil {
				return nil, err
			}
			if inplace && s.Flags.Changed("output") {
				return nil, fmt.Errorf("%s: -i and -o are mutually exclusive", name)
			}
			if s.Flags.Changed("output") && output == "" {
				return nil, fmt.Errorf("%s: output file must not be empty", name)
			}
			source := "stdout"
			if len(args) == 2 {
				source = args[1]
			}
			if inplace && source == "stdout" {
				return nil, fmt.Errorf("%s: -i requires a file as input", name)
			}

			query, err := gojq.Parse(args[0])
			if err != nil {
				return nil, err
			}
			inputs, err := readJQInputs(s, source, inputFormat == "yaml")
			if err != nil {
				return nil, err
			}
			if slurp {
				inputs = []any{inputs}
			}

			var result bytes.Buffer
			var previousRawString bool
			var hasResult, lastFalsy bool
			for _, input := range inputs {
				iter := query.RunWithContext(s.Context(), input)
				for {
					value, ok := iter.Next()
					if !ok {
						break
					}
					if err, ok := value.(error); ok {
						return nil, err
					}
					hasResult = true
					lastFalsy = value == nil || value == false
					str, isString := value.(string)
					rawString := raw && isString
					// Keep YAML documents separate and let consecutive raw strings
					// print one per line.
					if yamlOutput && result.Len() > 0 && (!previousRawString || !rawString) {
						result.WriteString("---\n")
					}
					previousRawString = rawString
					if rawString {
						result.WriteString(str)
						result.WriteByte('\n')
					} else if err := writeJQValue(&result, value, yamlOutput); err != nil {
						return nil, err
					}
				}
			}

			var statusErr error
			if exitStatus {
				switch {
				case !hasResult:
					statusErr = errors.New("filter produced no results")
				case lastFalsy:
					statusErr = errors.New("last filter result was false or null")
				}
			}

			if inplace {
				output = source
			}
			if output != "" {
				if err := os.WriteFile(s.Path(output), result.Bytes(), 0666); err != nil {
					return nil, err
				}
				return nil, statusErr
			}
			return func(*script.State) (stdout, stderr string, err error) {
				return result.String(), "", statusErr
			}, nil
		})
}

func readJQInputs(s *script.State, source string, yamlInput bool) ([]any, error) {
	var reader io.Reader
	if source == "stdout" {
		reader = strings.NewReader(s.Stdout())
	} else {
		file, err := os.Open(s.Path(source))
		if err != nil {
			return nil, err
		}
		defer file.Close()
		reader = file
	}

	var decode func(any) error
	if yamlInput {
		decode = yaml.NewDecoder(reader).Decode
	} else {
		decoder := json.NewDecoder(reader)
		decoder.UseNumber()
		decode = decoder.Decode
	}

	var inputs []any
	for {
		var input any
		if err := decode(&input); err != nil {
			if err == io.EOF {
				return inputs, nil
			}
			return nil, err
		}
		inputs = append(inputs, input)
	}
}

func writeJQValue(dst *bytes.Buffer, value any, yamlOutput bool) error {
	var data []byte
	var err error
	if yamlOutput {
		var buf bytes.Buffer
		encoder := yaml.NewEncoder(&buf)
		encoder.SetIndent(2)
		if err := encoder.Encode(jqYAMLValue(value)); err != nil {
			return err
		}
		if err := encoder.Close(); err != nil {
			return err
		}
		data = buf.Bytes()
	} else {
		data, err = json.MarshalIndent(value, "", "  ")
	}
	if err != nil {
		return err
	}
	dst.Write(data)
	if !bytes.HasSuffix(data, []byte("\n")) {
		dst.WriteByte('\n')
	}
	return nil
}

// Encode the number types used by gojq as plain YAML scalars. The YAML
// encoder would otherwise treat json.Number and *big.Int as strings.
func jqYAMLValue(value any) any {
	switch v := value.(type) {
	case json.Number:
		return &yaml.Node{Kind: yaml.ScalarNode, Value: v.String()}
	case *big.Int:
		return &yaml.Node{Kind: yaml.ScalarNode, Value: v.String()}
	case []any:
		items := make([]any, len(v))
		for i, item := range v {
			items[i] = jqYAMLValue(item)
		}
		return items
	case map[string]any:
		fields := make(map[string]any, len(v))
		for name, field := range v {
			fields[name] = jqYAMLValue(field)
		}
		return fields
	default:
		return v
	}
}
