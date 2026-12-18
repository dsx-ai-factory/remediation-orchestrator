// SPDX-FileCopyrightText: Copyright (c) 2026 NVIDIA CORPORATION & AFFILIATES. All rights reserved.
// SPDX-License-Identifier: Apache-2.0

// Command fwd is the login shell of a stand-in host that fronts the simulator.
// A real SSH server, such as a Teleport node agent, starts it as `fwd -c
// "<command>"`. It sends the command to the simulator's SSH endpoint for the
// node this host stands for and returns the output and the exit status.
//
// The simulator has no users. fwd therefore applies what a host applies to a
// login without sudo: a command from the short list of changes below is refused
// with the host's own message and never reaches the simulator.
package main

import (
	"bufio"
	"errors"
	"fmt"
	"os"
	"os/user"
	"slices"
	"strings"
	"time"

	"golang.org/x/crypto/ssh"
)

const defaultConfigPath = "/etc/mcsfwd.conf"

// config is read from KEY=VALUE lines.
type config struct {
	address  string
	user     string
	password string
	// node is the simulator node this host stands for.
	node string
	// privileged lists the logins that may change things.
	privileged []string
}

func loadConfig(path string) (config, error) {
	file, err := os.Open(path)
	if err != nil {
		return config{}, err
	}
	defer file.Close()
	cfg := config{user: "mcs", password: "mcs"}
	scanner := bufio.NewScanner(file)
	for scanner.Scan() {
		key, value, ok := strings.Cut(strings.TrimSpace(scanner.Text()), "=")
		if !ok || strings.HasPrefix(key, "#") {
			continue
		}
		switch key {
		case "MCS_ADDR":
			cfg.address = value
		case "MCS_USER":
			cfg.user = value
		case "MCS_PASSWORD":
			cfg.password = value
		case "NODE":
			cfg.node = value
		case "PRIVILEGED_LOGINS":
			cfg.privileged = strings.Split(value, ",")
		}
	}
	if cfg.address == "" || cfg.node == "" {
		return config{}, fmt.Errorf("%s needs MCS_ADDR and NODE", path)
	}
	return cfg, scanner.Err()
}

// sudoReads is what sudo allows a login without general sudo on this stand, the
// way one sudoers line for exact commands would on a real node: two reads of
// the management controller. Everything else under sudo asks for a password.
var sudoReads = []string{
	"sudo -n ipmitool sel elist last 30",
	"sudo -n ipmitool chassis status",
}

// denied returns the host's message for a change that a login without sudo may
// not make, or "" for a command that goes through.
func denied(command string) string {
	for _, part := range strings.FieldsFunc(command, func(r rune) bool { return r == ';' || r == '|' || r == '&' || r == '\n' }) {
		words := strings.Fields(strings.NewReplacer("'", "", `"`, "").Replace(part))
		if len(words) == 0 {
			continue
		}
		if slices.Contains(sudoReads, strings.Join(words, " ")) {
			continue
		}
		program := words[0][strings.LastIndex(words[0], "/")+1:]
		verb := ""
		if len(words) > 1 {
			verb = strings.ToLower(words[1])
		}
		switch program {
		case "sudo", "su":
			return "sudo: a password is required"
		case "scontrol":
			if slices.Contains([]string{"update", "create", "delete", "reboot", "shutdown", "reconfigure", "setdebug", "takeover", "power"}, verb) {
				return "slurm_update error: Access/permission denied"
			}
		case "scancel":
			return "scancel: error: Kill job error: Access/permission denied"
		case "systemctl":
			if slices.Contains([]string{"start", "stop", "restart", "reload", "enable", "disable", "mask", "kill", "reboot", "poweroff"}, verb) {
				return "Failed to " + verb + ": Interactive authentication required."
			}
		case "nvidia-smi":
			if slices.ContainsFunc(words[1:], func(w string) bool { return w == "--gpu-reset" || w == "-r" }) {
				return "Unable to reset GPUs: Insufficient Permissions"
			}
		case "reboot", "shutdown", "poweroff", "halt", "ipmitool":
			return program + ": must be superuser"
		}
	}
	return ""
}

func run() (int, error) {
	args := os.Args[1:]
	index := slices.Index(args, "-c")
	if index < 0 || index+1 >= len(args) {
		return 1, errors.New("this stand-in host runs commands only: no interactive shell")
	}
	command := args[index+1]

	path := os.Getenv("MCSFWD_CONFIG")
	if path == "" {
		path = defaultConfigPath
	}
	cfg, err := loadConfig(path)
	if err != nil {
		return 1, err
	}

	login := os.Getenv("USER")
	if current, lookupErr := user.Current(); lookupErr == nil {
		login = current.Username
	}
	if !slices.Contains(cfg.privileged, login) {
		if message := denied(command); message != "" {
			return 1, errors.New(message)
		}
	}

	client, err := ssh.Dial("tcp", cfg.address, &ssh.ClientConfig{
		User: cfg.user,
		Auth: []ssh.AuthMethod{ssh.Password(cfg.password)},
		// The simulator makes a new host key at every start.
		HostKeyCallback: ssh.InsecureIgnoreHostKey(),
		Timeout:         10 * time.Second,
	})
	if err != nil {
		return 255, fmt.Errorf("simulator unreachable: %w", err)
	}
	defer client.Close()
	session, err := client.NewSession()
	if err != nil {
		return 255, err
	}
	defer session.Close()
	if err := session.Setenv("MAESTRO_TARGET_NODE", cfg.node); err != nil {
		return 255, err
	}
	session.Stdin, session.Stdout, session.Stderr = os.Stdin, os.Stdout, os.Stderr
	if err := session.Run(command); err != nil {
		var exit *ssh.ExitError
		if errors.As(err, &exit) {
			return exit.ExitStatus(), nil
		}
		return 255, err
	}
	return 0, nil
}

func main() {
	code, err := run()
	if err != nil {
		fmt.Fprintln(os.Stderr, err)
	}
	os.Exit(code)
}
