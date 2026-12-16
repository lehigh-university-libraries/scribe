package main

import (
	"bufio"
	"context"
	"encoding/base64"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"os"
	"regexp"
	"sort"
	"strings"
	"time"

	"golang.org/x/oauth2/google"
)

var variableName = regexp.MustCompile(`^[A-Z_][A-Z0-9_]*$`)

func main() {
	if err := run(); err != nil {
		fmt.Fprintln(os.Stderr, "refresh on-prem environment:", err)
		os.Exit(1)
	}
}

// refresh-onprem-env.sh mounts the VM key read-only at this exact path.
// DefaultClient must use the same key as the project identity check.
func readVMCredentials() ([]byte, error) {
	const mount = "/run/vm-key"
	if os.Getenv("GOOGLE_APPLICATION_CREDENTIALS") != mount {
		return nil, errors.New("expected the VM credential mount")
	}
	return os.ReadFile(mount)
}

func run() error {
	input, err := io.ReadAll(io.LimitReader(os.Stdin, (1<<20)+1))
	if err != nil {
		return err
	}
	if len(input) > 1<<20 {
		return errors.New(".env is too large")
	}
	workspace := ""
	scanner := bufio.NewScanner(strings.NewReader(string(input)))
	for scanner.Scan() {
		if value, ok := strings.CutPrefix(scanner.Text(), "SCRIBE_DEPLOYMENT_WORKSPACE="); ok {
			workspace = strings.Trim(value, `"'`)
		}
	}
	if err := scanner.Err(); err != nil {
		return err
	}
	if workspace != "prod" && workspace != "dev" {
		return errors.New(".env must select SCRIBE_DEPLOYMENT_WORKSPACE=prod or dev")
	}
	credentials, err := readVMCredentials()
	if err != nil {
		return errors.New("cannot read VM credentials")
	}
	var identity struct {
		ProjectID string `json:"project_id"`
	}
	if err := json.Unmarshal(credentials, &identity); err != nil || !regexp.MustCompile(`^[a-z][a-z0-9-]{4,28}[a-z0-9]$`).MatchString(identity.ProjectID) {
		return errors.New("invalid project in VM credentials")
	}
	ctx, cancel := context.WithTimeout(context.Background(), 30*time.Second)
	defer cancel()
	client, err := google.DefaultClient(ctx, "https://www.googleapis.com/auth/cloud-platform")
	if err != nil {
		return errors.New("cannot initialize VM identity")
	}
	name := "scribe"
	if workspace == "dev" {
		name = "scribe-dev"
	}
	request, err := http.NewRequestWithContext(ctx, http.MethodGet, "https://secretmanager.googleapis.com/v1/projects/"+identity.ProjectID+"/secrets/"+name+"-onprem-environment/versions/latest:access", nil)
	if err != nil {
		return err
	}
	response, err := client.Do(request)
	if err != nil {
		return errors.New("cannot fetch Terraform environment")
	}
	defer response.Body.Close()
	if response.StatusCode != http.StatusOK {
		return fmt.Errorf("fetch Terraform environment: HTTP %d", response.StatusCode)
	}
	var payload struct {
		Payload struct {
			Data string `json:"data"`
		} `json:"payload"`
	}
	if err := json.NewDecoder(io.LimitReader(response.Body, 1<<20)).Decode(&payload); err != nil {
		return errors.New("invalid Terraform environment response")
	}
	data, err := base64.StdEncoding.DecodeString(payload.Payload.Data)
	if err != nil {
		return errors.New("invalid Terraform environment encoding")
	}
	var values map[string]string
	if err := json.Unmarshal(data, &values); err != nil || values["SCRIBE_DEPLOYMENT_WORKSPACE"] != workspace || values["SECRET_MANAGER_PROJECT_ID"] != identity.ProjectID {
		return errors.New("terraform environment does not match the VM identity and workspace")
	}
	output, err := mergeEnvironment(string(input), values)
	if err != nil {
		return err
	}
	_, err = io.WriteString(os.Stdout, output)
	return err
}

func mergeEnvironment(input string, values map[string]string) (string, error) {
	for name, value := range values {
		if !variableName.MatchString(name) || strings.ContainsAny(value, "\x00\r\n") {
			return "", errors.New("invalid Terraform environment value")
		}
	}
	var output strings.Builder
	generationPresent := false
	scanner := bufio.NewScanner(strings.NewReader(input))
	for scanner.Scan() {
		line := scanner.Text()
		name, _, found := strings.Cut(line, "=")
		if found {
			if name == "SCRIBE_DATA_GENERATION" {
				generationPresent = true
			}
			if _, managed := values[name]; managed && name != "SCRIBE_DATA_GENERATION" {
				continue
			}
		}
		output.WriteString(line + "\n")
	}
	if err := scanner.Err(); err != nil {
		return "", err
	}
	if generationPresent {
		delete(values, "SCRIBE_DATA_GENERATION")
	}
	names := make([]string, 0, len(values))
	for name := range values {
		names = append(names, name)
	}
	sort.Strings(names)
	for _, name := range names {
		value := strings.ReplaceAll(values[name], `\`, `\\`)
		value = strings.ReplaceAll(value, `'`, `\'`)
		fmt.Fprintf(&output, "%s='%s'\n", name, value)
	}
	return output.String(), nil
}
