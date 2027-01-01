// SPDX-License-Identifier: AGPL-3.0-only

package simbridge

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"os/exec"
	"regexp"
	"slices"
	"strings"
	"time"
)

const nx620v = "/usr/sbin/mobile_cli send_at_cmd"

// chooseAT returns how to reach the SIM. setting is an AT program with its fixed arguments, or
// "auto" to recognize the router by the name its kernel reports.
func chooseAT(setting, compatible string) (atFunc, string, error) {
	if setting != "auto" {
		argv := strings.Fields(setting)
		if len(argv) == 0 {
			return nil, "", errors.New("-at must name a program")
		}
		return atCommand(argv), "AT program", nil
	}
	if slices.Contains(strings.Split(compatible, "\x00"), "intelbras,gx3000") {
		return (&qmiSIM{run: output}).at, "Intelbras GX3000", nil
	}
	return atCommand(strings.Fields(nx620v)), "TP-Link NX620v", nil
}

func compatible() string {
	b, _ := os.ReadFile("/proc/device-tree/compatible")
	return string(b)
}

// output runs a program without a shell and returns what it printed, even if it reports an error.
func output(ctx context.Context, argv ...string) (string, error) {
	c := exec.CommandContext(ctx, argv[0], argv[1:]...)
	c.WaitDelay = time.Second
	out, err := c.Output()
	if ctx.Err() != nil {
		return "", errors.New("modem timeout")
	}
	var ee *exec.ExitError
	if err != nil && !errors.As(err, &ee) {
		return "", errors.New("cannot run the AT program")
	}
	return string(out), nil
}

// qmiSIM answers the SIM commands of a Fibocom FM160 running OpenWrt. That modem refuses AT+CCHO,
// AT+CGLA and AT+CCHC, so they become QMI requests. Everything else goes to the AT service.
//
// The modem closes the SIM channel when the QMI client that opened it is released. One client is
// therefore kept from open to close. The bridge runs one command at a time, so no lock is needed.
type qmiSIM struct {
	run    func(ctx context.Context, argv ...string) (string, error)
	client string
}

var (
	reOpen   = regexp.MustCompile(`^AT\+CCHO="([0-9A-F]{10,32})"$`)
	reSend   = regexp.MustCompile(`^AT\+CGLA=([1-9]\d?),\d+,"([0-9A-F]+)"$`)
	reClose  = regexp.MustCompile(`^AT\+CCHC=([1-9]\d?)$`)
	reClient = regexp.MustCompile(`^\d{1,3}$`)
)

func (q *qmiSIM) uqmi(ctx context.Context, args ...string) (string, error) {
	return q.run(ctx, append([]string{"uqmi", "-s", "-d", "/dev/wwan0qmi0", "-t", "4000"}, args...)...)
}

func (q *qmiSIM) sim(ctx context.Context, args ...string) (string, error) {
	return q.uqmi(ctx, append([]string{"--set-client-id", "uim," + q.client, "--keep-client-id", "uim"}, args...)...)
}

func (q *qmiSIM) release(ctx context.Context) {
	if q.client != "" {
		_, _ = q.uqmi(ctx, "--set-client-id", "uim,"+q.client, "--release-client-id", "uim")
		q.client = ""
	}
}

func (q *qmiSIM) at(ctx context.Context, cmd string) (string, error) {
	if m := reOpen.FindStringSubmatch(cmd); m != nil {
		q.release(ctx) // one left by a close that failed
		id, err := q.uqmi(ctx, "--get-client-id", "uim")
		if err != nil {
			return "", err
		}
		if id = strings.TrimSpace(id); !reClient.MatchString(id) {
			return "ERROR", nil
		}
		q.client = id
		raw, err := q.sim(ctx, "--uim-channel-open", m[1], "--uim-slot", "1")
		var r struct {
			Channel int `json:"channel_id"`
		}
		if err != nil || json.Unmarshal([]byte(raw), &r) != nil || r.Channel < 1 {
			// The channel may be open although its answer was lost: releasing the client closes it.
			c, cancel := context.WithTimeout(context.WithoutCancel(ctx), atTimeout)
			defer cancel()
			q.release(c)
			return "ERROR", err
		}
		return fmt.Sprintf("+CCHO: %d\nOK", r.Channel), nil
	}
	if m := reSend.FindStringSubmatch(cmd); m != nil {
		if q.client == "" {
			return "ERROR", nil
		}
		raw, err := q.sim(ctx, "--uim-apdu-send", m[2], "--uim-slot", "1", "--uim-channel-id", m[1])
		if err != nil {
			return "", err
		}
		var r struct {
			Response string `json:"response"`
		}
		if json.Unmarshal([]byte(raw), &r) != nil || r.Response == "" {
			return "ERROR", nil
		}
		return fmt.Sprintf("+CGLA: %d,\"%s\"\nOK", len(r.Response), r.Response), nil
	}
	if m := reClose.FindStringSubmatch(cmd); m != nil {
		if q.client != "" {
			_, _ = q.sim(ctx, "--uim-channel-close", "--uim-slot", "1", "--uim-channel-id", m[1])
			q.release(ctx)
		}
		return "OK", nil
	}
	request, _ := json.Marshal(map[string]any{"at_port": "/dev/wwan0at0", "at_cmd": cmd, "timeout": 4})
	raw, err := q.run(ctx, "ubus", "call", "at-daemon", "sendat", string(request))
	if err != nil {
		return "", err
	}
	var r struct {
		Response string `json:"response"`
	}
	if json.Unmarshal([]byte(raw), &r) != nil {
		return "ERROR", nil
	}
	return r.Response, nil
}
