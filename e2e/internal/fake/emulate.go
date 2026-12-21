package main

import (
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"io/fs"
	"os"
	"path/filepath"
	"slices"
	"strings"
)

// emulate answers a call no scenario rule matched, for the tools whose
// state a test needs across calls: a one-keychain security, secret-tool and
// busctl. Entries are kept in $FAKE_STATE_DIR/secrets.json, keyed by tool
// and attributes. It reports whether it handled the call.
func emulate(dir, name string, args []string, stdin string) (int, bool) {
	switch name {
	case "security":
		return emulateSecurity(dir, args, stdin), true
	case "secret-tool":
		return emulateSecretTool(dir, args, stdin), true
	case "busctl":
		return emulateBusctl(args), true
	}
	return 0, false
}

func emulateSecurity(dir string, args []string, stdin string) int {
	if len(args) > 0 && args[0] == "-i" {
		// Interactive mode: one command per line; the first failure's code.
		for _, line := range strings.Split(stdin, "\n") {
			if fields := strings.Fields(line); len(fields) > 0 {
				if code := securityCommand(dir, fields); code != 0 {
					return code
				}
			}
		}
		return 0
	}
	if len(args) == 0 {
		return 2
	}
	return securityCommand(dir, args)
}

const notFound = "security: SecKeychainSearchCopyNext: The specified item could not be found in the keychain.\n"

func securityCommand(dir string, args []string) int {
	opts := map[string]string{}
	flags := map[string]bool{}
	for i := 1; i < len(args); i++ {
		switch a := args[i]; a {
		case "-s", "-a", "-w", "-X", "-l":
			if i+1 < len(args) && !(a == "-w" && strings.HasPrefix(args[i+1], "-")) {
				opts[a] = args[i+1]
				i++
			} else {
				flags[a] = true
			}
		default:
			flags[a] = true
		}
	}
	key := "keychain service=" + opts["-s"] + " account=" + opts["-a"]
	secrets := loadSecrets(dir)
	switch args[0] {
	case "add-generic-password":
		value := opts["-w"]
		if x, ok := opts["-X"]; ok {
			b, err := hex.DecodeString(x)
			if err != nil {
				fmt.Fprintln(os.Stderr, "security: bad hex")
				return 1
			}
			value = string(b)
		}
		if _, exists := secrets[key]; exists && !flags["-U"] {
			fmt.Fprintln(os.Stderr, "security: SecKeychainItemCreateFromContent: The specified item already exists in the keychain.")
			return 45
		}
		secrets[key] = value
		saveSecrets(dir, secrets)
		return 0
	case "find-generic-password":
		value, ok := secrets[key]
		if !ok {
			os.Stderr.WriteString(notFound)
			return 44
		}
		if flags["-w"] {
			fmt.Println(value)
		}
		return 0
	case "delete-generic-password":
		if _, ok := secrets[key]; !ok {
			os.Stderr.WriteString(notFound)
			return 44
		}
		delete(secrets, key)
		saveSecrets(dir, secrets)
		return 0
	}
	fmt.Fprintf(os.Stderr, "fake security: unknown command %q\n", args[0])
	return 1
}

func emulateSecretTool(dir string, args []string, stdin string) int {
	if len(args) == 0 {
		return 2
	}
	cmd, rest := args[0], args[1:]
	if cmd == "store" {
		for len(rest) > 0 && strings.HasPrefix(rest[0], "--label") {
			if rest[0] == "--label" && len(rest) > 1 {
				rest = rest[2:]
			} else {
				rest = rest[1:]
			}
		}
	}
	if len(rest)%2 != 0 || len(rest) == 0 {
		fmt.Fprintln(os.Stderr, "fake secret-tool: attributes must come in pairs")
		return 2
	}
	var pairs []string
	for i := 0; i < len(rest); i += 2 {
		pairs = append(pairs, rest[i]+"="+rest[i+1])
	}
	slices.Sort(pairs)
	key := "secret-service " + strings.Join(pairs, " ")
	secrets := loadSecrets(dir)
	switch cmd {
	case "store":
		secrets[key] = stdin
		saveSecrets(dir, secrets)
		return 0
	case "lookup":
		value, ok := secrets[key]
		if !ok {
			return 1
		}
		fmt.Print(value)
		return 0
	case "clear":
		delete(secrets, key)
		saveSecrets(dir, secrets)
		return 0
	}
	fmt.Fprintf(os.Stderr, "fake secret-tool: unknown command %q\n", cmd)
	return 2
}

// emulateBusctl answers as a session bus with an unlocked Secret Service.
func emulateBusctl(args []string) int {
	for _, a := range args {
		switch a {
		case "list":
			fmt.Println("org.freedesktop.secrets - - - (activatable) - -")
			return 0
		case "get-property":
			fmt.Println("b false")
			return 0
		}
	}
	return 0
}

func loadSecrets(dir string) map[string]string {
	secrets := map[string]string{}
	b, err := os.ReadFile(filepath.Join(dir, "secrets.json"))
	if errors.Is(err, fs.ErrNotExist) {
		return secrets
	}
	if err != nil {
		panic(err)
	}
	if err := json.Unmarshal(b, &secrets); err != nil {
		panic(err)
	}
	return secrets
}

func saveSecrets(dir string, secrets map[string]string) {
	b, err := json.Marshal(secrets)
	if err != nil {
		panic(err)
	}
	if err := os.WriteFile(filepath.Join(dir, "secrets.json"), b, 0o600); err != nil {
		panic(err)
	}
}
