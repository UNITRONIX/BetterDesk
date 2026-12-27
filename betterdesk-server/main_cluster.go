package main

import (
	"encoding/json"
	"errors"
	"flag"
	"fmt"
	"io"
	"os"
	"strconv"
	"strings"
	"time"

	"github.com/unitronix/betterdesk-server/cluster/cli"
	"github.com/unitronix/betterdesk-server/config"
	"github.com/unitronix/betterdesk-server/crypto/configvault"
	"github.com/unitronix/betterdesk-server/db"
)

type clusterCommandSelection struct {
	name string
}

var clusterCommandFlags = map[string]string{
	"cluster-init":           "init",
	"cluster-join":           "join",
	"cluster-join-token":     "join-token",
	"cluster-status":         "status",
	"cluster-verify":         "verify",
	"cluster-repair":         "repair",
	"cluster-set-name":       "set-name",
	"cluster-forget":         "forget",
	"cluster-pending":        "pending",
	"cluster-approve":        "approve",
	"cluster-reject":         "reject",
	"cluster-revoke":         "revoke",
	"cluster-promote":        "promote",
	"cluster-set-role":       "set-role",
	"cluster-set-capability": "set-capability",
	"cluster-audit":          "audit",
}

func selectedClusterCommand() (clusterCommandSelection, error) {
	var selected []string
	flag.Visit(func(f *flag.Flag) {
		if cmd, ok := clusterCommandFlags[f.Name]; ok {
			selected = append(selected, cmd)
		}
	})
	if len(selected) > 1 {
		return clusterCommandSelection{}, fmt.Errorf("choose exactly one cluster command (got -cluster-%s)", strings.Join(selected, ", -cluster-"))
	}
	if len(selected) == 0 {
		return clusterCommandSelection{}, nil
	}
	return clusterCommandSelection{name: selected[0]}, nil
}

func clusterErrorOutput(jsonOut bool, w io.Writer, err error) {
	if jsonOut {
		_ = json.NewEncoder(w).Encode(map[string]any{"ok": false, "error": err.Error()})
	}
	fmt.Fprintf(os.Stderr, "cluster: %v\n", err)
}

func clusterCommandOutput(jsonOut bool, w io.Writer, v any) {
	if jsonOut {
		if err := cli.PrintJSON(w, v); err != nil {
			fmt.Fprintf(os.Stderr, "cluster: encode output: %v\n", err)
		}
		return
	}
	cli.WriteHuman(w, v)
}

func parseOnOff(raw string) (bool, error) {
	switch strings.ToLower(strings.TrimSpace(raw)) {
	case "on", "true", "yes", "1", "enable", "enabled":
		return true, nil
	case "off", "false", "no", "0", "disable", "disabled":
		return false, nil
	default:
		return false, fmt.Errorf("expected on or off, got %q", raw)
	}
}

// runClusterCommand executes one -cluster-* one-shot command and returns the
// process exit code. Output is JSON with -json; secrets are never written to
// logs or reports.
func runClusterCommand(cfg *config.Config, selection clusterCommandSelection, stdout, stderr io.Writer) int {
	database, err := db.Open(cfg.DBPath)
	if err != nil {
		clusterErrorOutput(clusterJSON, stdout, fmt.Errorf("open database: %w", err))
		return 1
	}
	defer database.Close()
	if err := database.Migrate(); err != nil {
		clusterErrorOutput(clusterJSON, stdout, fmt.Errorf("migrate database: %w", err))
		return 1
	}
	if err := configureConfigEncryption(cfg, database); err != nil {
		clusterErrorOutput(clusterJSON, stdout, fmt.Errorf("configuration encryption: %w", err))
		return 1
	}
	var codec *configvault.Codec
	if key, _, keyErr := resolveMasterKey(cfg, false); keyErr == nil {
		prev, prevErr := previousMasterKeys()
		if prevErr != nil {
			clusterErrorOutput(clusterJSON, stdout, prevErr)
			return 1
		}
		codec = configvault.NewCodec(key, prev...)
	}
	store, ok := database.(db.ClusterStore)
	if !ok {
		clusterErrorOutput(clusterJSON, stdout, errors.New("database does not support cluster storage"))
		return 1
	}
	env := &cli.Env{
		DB:         database,
		Store:      store,
		KeyFile:    cfg.KeyFile,
		Codec:      codec,
		InstanceID: cfg.InstanceID,
		Version:    Version,
	}
	actor := strings.TrimSpace(clusterActor)
	if actor == "" {
		actor = "cli"
	}
	args := flag.Args()
	fail := func(err error) int {
		clusterErrorOutput(clusterJSON, stdout, err)
		return 1
	}
	success := func(result any) int {
		clusterCommandOutput(clusterJSON, stdout, result)
		return 0
	}

	switch selection.name {
	case "init":
		res, err := cli.Init(env, cfg, cli.InitOptions{
			InstanceID:   cfg.InstanceID,
			InstanceName: cfg.InstanceName,
			Mode:         cfg.Mode,
			AdvertiseURL: cfg.ClusterAdvertiseURL,
			PublicURL:    cfg.PublicAPIURL,
			APIKeyEnv:    os.Getenv("API_KEY"),
			JWTSecretEnv: cfg.JWTSecret,
			Actor:        actor,
		})
		if err != nil {
			return fail(err)
		}
		return success(res)

	case "join":
		token := strings.TrimSpace(clusterJoinTokenValue)
		if token == "" && len(args) > 0 {
			token = strings.TrimSpace(args[0])
		}
		if token == "" {
			token = strings.TrimSpace(os.Getenv("CLUSTER_JOIN_TOKEN"))
		}
		res, err := cli.Join(env, cfg, cli.JoinOptions{
			Token:        token,
			InstanceID:   cfg.InstanceID,
			InstanceName: cfg.InstanceName,
			Mode:         cfg.Mode,
			AdvertiseURL: cfg.ClusterAdvertiseURL,
			PublicURL:    cfg.PublicAPIURL,
			OriginIP:     strings.TrimSpace(os.Getenv("CLUSTER_ORIGIN_IP")),
			Actor:        actor,
		})
		if err != nil {
			return fail(err)
		}
		return success(res)

	case "join-token":
		ttl := time.Duration(clusterTokenTTL) * time.Second
		if clusterTokenTTL <= 0 {
			ttl = cli.DefaultJoinTokenTTL
		}
		res, err := cli.CreateJoinToken(env, actor, ttl)
		if err != nil {
			return fail(err)
		}
		return success(res)

	case "status":
		res, err := cli.Status(env, cfg)
		if err != nil {
			return fail(err)
		}
		return success(res)

	case "verify":
		res, err := cli.Verify(env, cfg)
		if err != nil {
			return fail(err)
		}
		clusterCommandOutput(clusterJSON, stdout, res)
		if !res.OK {
			return 1
		}
		return 0

	case "repair":
		res, err := cli.Repair(env, cfg, clusterRepairKind, cfg.InstanceName, cfg.ClusterAdvertiseURL, cfg.PublicAPIURL, os.Getenv("API_KEY"), cfg.JWTSecret, actor)
		if err != nil {
			return fail(err)
		}
		return success(res)

	case "set-name":
		name := strings.Join(args, " ")
		if strings.TrimSpace(clusterSetNameID) == "" || strings.TrimSpace(name) == "" {
			return fail(errors.New("usage: -cluster-set-name <id> <name>"))
		}
		inst, err := cli.Rename(env, actor, clusterSetNameID, name)
		if err != nil {
			return fail(err)
		}
		return success(map[string]any{"action": "cluster-set-name", "ok": true, "instance_id": inst.ID, "name": inst.Name})

	case "forget":
		id := strings.TrimSpace(clusterForgetID)
		if id == "" && len(args) > 0 {
			id = args[0]
		}
		if err := cli.Forget(env, cfg, cli.ForgetOptions{ID: id, Actor: actor, Force: clusterForce}); err != nil {
			return fail(err)
		}
		return success(map[string]any{"action": "cluster-forget", "ok": true, "instance_id": id})

	case "pending":
		res, err := cli.Pending(env, cfg)
		if err != nil {
			return fail(err)
		}
		return success(res)

	case "approve":
		id := strings.TrimSpace(clusterApproveID)
		if id == "" && len(args) > 0 {
			id = args[0]
		}
		if err := cli.Approve(env, actor, id); err != nil {
			return fail(err)
		}
		return success(map[string]any{"action": "cluster-approve", "ok": true, "instance_id": id})

	case "reject":
		id := strings.TrimSpace(clusterRejectID)
		if id == "" && len(args) > 0 {
			id = args[0]
		}
		if err := cli.Reject(env, actor, id); err != nil {
			return fail(err)
		}
		return success(map[string]any{"action": "cluster-reject", "ok": true, "instance_id": id})

	case "revoke":
		id := strings.TrimSpace(clusterRevokeID)
		if id == "" && len(args) > 0 {
			id = args[0]
			args = args[1:]
		}
		reason := strings.TrimSpace(clusterReason)
		if reason == "" && len(args) > 0 {
			reason = strings.Join(args, " ")
		}
		if err := cli.Revoke(env, actor, id, reason); err != nil {
			return fail(err)
		}
		result := map[string]any{"action": "cluster-revoke", "ok": true, "instance_id": id, "reason": reason}
		if clusterRotateCredentials {
			rot, err := cli.RotateSharedCredentials(env, actor, id)
			if err != nil {
				return fail(fmt.Errorf("instance revoked, but shared credential rotation failed: %w", err))
			}
			result["credentials_rotated"] = rot.Changed
			result["message"] = rot.Summary
		}
		return success(result)

	case "promote":
		id := strings.TrimSpace(clusterPromoteID)
		if id == "" && len(args) > 0 {
			id = args[0]
		}
		if err := cli.Promote(env, actor, id); err != nil {
			return fail(err)
		}
		return success(map[string]any{"action": "cluster-promote", "ok": true, "instance_id": id, "role": db.InstanceRolePrimary})

	case "set-role":
		id := strings.TrimSpace(clusterSetRoleID)
		role := ""
		if id != "" && len(args) > 0 {
			role = args[0]
		} else if id == "" && len(args) >= 2 {
			id, role = args[0], args[1]
		}
		if id == "" || role == "" {
			return fail(errors.New("usage: -cluster-set-role <id> <primary|member>"))
		}
		if err := cli.SetRole(env, actor, id, role); err != nil {
			return fail(err)
		}
		return success(map[string]any{"action": "cluster-set-role", "ok": true, "instance_id": id, "role": strings.ToLower(role)})

	case "set-capability":
		id := strings.TrimSpace(clusterSetCapabilityID)
		capability, state := "", ""
		if id != "" && len(args) >= 2 {
			capability, state = args[0], args[1]
		} else if id == "" && len(args) >= 3 {
			id, capability, state = args[0], args[1], args[2]
		}
		if id == "" || capability == "" || state == "" {
			return fail(errors.New("usage: -cluster-set-capability <id> <capability> <on|off>"))
		}
		enabled, err := parseOnOff(state)
		if err != nil {
			return fail(err)
		}
		if err := cli.SetCapability(env, actor, id, capability, enabled); err != nil {
			return fail(err)
		}
		return success(map[string]any{"action": "cluster-set-capability", "ok": true, "instance_id": id, "capability": capability, "enabled": enabled})

	case "audit":
		limit := 100
		if clusterAuditLimit > 0 {
			limit = clusterAuditLimit
		}
		res, err := cli.Audit(env, limit)
		if err != nil {
			return fail(err)
		}
		return success(res)
	}
	return fail(fmt.Errorf("unknown cluster command %q", selection.name))
}

func parseClusterIntFlag(raw string, fallback int) int {
	n, err := strconv.Atoi(strings.TrimSpace(raw))
	if err != nil {
		return fallback
	}
	return n
}
