package main

import (
	"bufio"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"syscall"
	"time"
)

// background starts a hidden copier command that goes on after this process ends: the owner of the
// desktop clipboard, a mount, or the agent. Its input has the token, so it goes through a pipe.
// background returns when the command reports that it is ready.
func (c *Client) background(command string, input any) error {
	executable, err := os.Executable()
	if err != nil {
		return err
	}
	b, err := json.Marshal(input)
	if err != nil {
		return err
	}
	if err = os.MkdirAll(stateDir(), 0o700); err != nil {
		return err
	}
	log, err := os.OpenFile(filepath.Join(stateDir(), "background.log"), os.O_CREATE|os.O_APPEND|os.O_WRONLY, 0o600)
	if err != nil {
		return err
	}
	defer log.Close()
	answers, stdout, err := os.Pipe()
	if err != nil {
		return err
	}
	defer answers.Close()
	cmd := exec.Command(executable, command)
	cmd.Stdin = strings.NewReader(string(b))
	cmd.Stdout = stdout
	cmd.Stderr = log
	cmd.SysProcAttr = &syscall.SysProcAttr{Setsid: true}
	err = cmd.Start()
	stdout.Close()
	if err != nil {
		return err
	}
	go cmd.Wait() //nolint:errcheck // It reports errors in the log. Wait only removes the zombie.
	_ = answers.SetReadDeadline(time.Now().Add(20 * time.Second))
	answer, err := bufio.NewReader(answers).ReadString('\n')
	if err != nil {
		_ = cmd.Process.Kill()
		return fmt.Errorf("copier %s did not start: %w; see %s", command, err, log.Name())
	}
	if answer != readyLine {
		return errors.New(strings.TrimSpace(answer))
	}
	return nil
}

const readyLine = "ready\n"

// inBackground is the other side: it reads the input, runs the command, and sends one line.
func inBackground(input any, run func(ready func()) error) error {
	b, err := io.ReadAll(os.Stdin)
	if err != nil {
		return err
	}
	if err = json.Unmarshal(b, input); err != nil {
		return err
	}
	isReady := false
	err = run(func() {
		isReady = true
		fmt.Print(readyLine)
		os.Stdout.Close() // The starter goes on, and the pipe has no reader any more.
	})
	if err != nil && !isReady {
		fmt.Println(strings.ReplaceAll(err.Error(), "\n", "; "))
	}
	return err
}
