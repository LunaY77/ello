package collab

import (
	"net/http"
	"strings"

	"github.com/spf13/cobra"

	"github.com/LunaY77/ello/cli/internal/api"
	"github.com/LunaY77/ello/cli/internal/clictx"
)

var validPeerPolicies = []string{"always_allow", "ask", "deny"}

func newPeerCmd(rt *clictx.Runtime) *cobra.Command {
	peerCmd := &cobra.Command{
		Use:     "peer",
		Aliases: []string{"peers"},
		Short:   "Manage paired peer Ello servers (invite/join/list/revoke/allow)",
	}
	peerCmd.AddCommand(
		newPeerInviteCmd(rt),
		newPeerJoinCmd(rt),
		newPeerListCmd(rt),
		newPeerRevokeCmd(rt),
		newPeerAllowCmd(rt),
	)
	return peerCmd
}

func newPeerInviteCmd(rt *clictx.Runtime) *cobra.Command {
	var (
		ttlSeconds    int32
		endpoint      string
		label         string
		transportHint string
	)
	const hint = "ello peer invite [--ttl 300] [--endpoint <url>] [--label <name>] [--transport-hint direct|relay] [--dry-run]"
	cmd := &cobra.Command{
		Use:   "invite",
		Short: "Issue a one-time ello://pair?v=1&...&r=p peer server invite URI (host-only)",
		Args:  cobra.NoArgs,
		RunE: rt.Run(hint, func(cmd *cobra.Command, _ []string) error {
			if err := clictx.Check(
				clictx.When(cmd.Flags().Changed("ttl"), clictx.IntRange("--ttl", int(ttlSeconds), 60, 900)),
				clictx.NoControl("--endpoint", endpoint),
				clictx.NoControl("--label", label),
				clictx.OneOf("--transport-hint", transportHint, []string{"direct", "relay"}),
			); err != nil {
				return err
			}
			req := &api.CreatePeerInviteRequest{
				Endpoint:      api.NonEmptyPtr(endpoint),
				Label:         api.NonEmptyPtr(label),
				TransportHint: api.NonEmptyPtr(transportHint),
			}
			if cmd.Flags().Changed("ttl") {
				req.TtlSeconds = api.Ptr(ttlSeconds)
			}
			return rt.ExecSimpleMutation(cmd, hint, clictx.MutationSpec{
				Method:      http.MethodPost,
				Path:        "/v1/peers/codes",
				Body:        req,
				HostOnlyCmd: "ello peer invite",
			}, func(client *api.Client, _ clictx.CallerContext) (any, error) {
				return client.CreatePeerInvite(cmd.Context(), req)
			})
		}),
	}
	cmd.Flags().Int32Var(&ttlSeconds, "ttl", 300, "Invite expiration TTL in seconds (60-900)")
	cmd.Flags().StringVar(&endpoint, "endpoint", "", "Explicit reachable HTTP(S) endpoint URL (defaults to Tailscale/LAN auto-detection)")
	cmd.Flags().StringVar(&label, "label", "", "Optional friendly label for the joining peer")
	cmd.Flags().StringVar(&transportHint, "transport-hint", "direct", "Transport hint: direct|relay")
	return cmd
}

func newPeerJoinCmd(rt *clictx.Runtime) *cobra.Command {
	var (
		name              string
		trust             bool
		advertiseEndpoint string
	)
	const hint = "ello peer join <uri> [--name <alias>] [--trust] [--advertise-endpoint <url>] [--dry-run]"
	cmd := &cobra.Command{
		Use:   "join <uri>",
		Short: "Join a remote peer server using an ello://pair?v=1&...&r=p URI (host-only)",
		Args:  cobra.ExactArgs(1),
		RunE: rt.Run(hint, func(cmd *cobra.Command, args []string) error {
			uri := strings.TrimSpace(args[0])
			if err := clictx.Check(
				clictx.Required("uri", uri),
				clictx.NoControl("uri", uri),
				clictx.NoControl("--name", name),
				clictx.NoControl("--advertise-endpoint", advertiseEndpoint),
			); err != nil {
				return err
			}
			req := &api.JoinPeerRequest{
				Uri:               uri,
				Name:              api.NonEmptyPtr(name),
				Trust:             trust,
				AdvertiseEndpoint: api.NonEmptyPtr(advertiseEndpoint),
			}
			return rt.ExecSimpleMutation(cmd, hint, clictx.MutationSpec{
				Method:      http.MethodPost,
				Path:        "/v1/peers/join",
				Body:        req,
				HostOnlyCmd: "ello peer join",
			}, func(client *api.Client, _ clictx.CallerContext) (any, error) {
				return client.JoinPeer(cmd.Context(), req)
			})
		}),
	}
	cmd.Flags().StringVar(&name, "name", "", "Local alias name for the paired server")
	cmd.Flags().BoolVar(&trust, "trust", false, "Automatically grant default always_allow inbound policy for this peer")
	cmd.Flags().StringVar(&advertiseEndpoint, "advertise-endpoint", "", "Optional local reachable endpoint URL for bidirectional dialing (omit for NAT zero-inbound peers)")
	return cmd
}

func newPeerListCmd(rt *clictx.Runtime) *cobra.Command {
	var includeRevoked bool
	const hint = "ello peer list [--include-revoked] [--fields <cols>]"
	cmd := &cobra.Command{
		Use:   "list",
		Short: "List paired peer servers with status, freshness, and cached remote Bots",
		Args:  cobra.NoArgs,
		RunE: rt.Run(hint, func(cmd *cobra.Command, _ []string) error {
			client, _, err := rt.V1Client(cmd, hint)
			if err != nil {
				return err
			}
			resp, err := client.ListPeers(cmd.Context(), &api.ListPeersRequest{
				IncludeRevoked: includeRevoked,
			})
			if err != nil {
				return err
			}
			if resp.Items == nil {
				resp.Items = []api.PairedServerView{}
			}
			return rt.WriteResult(cmd, resp)
		}),
	}
	cmd.Flags().BoolVar(&includeRevoked, "include-revoked", false, "Include revoked peer servers in output")
	return cmd
}

func newPeerRevokeCmd(rt *clictx.Runtime) *cobra.Command {
	const hint = "ello peer revoke <peer> [--dry-run]"
	return &cobra.Command{
		Use:   "revoke <peer>",
		Short: "Revoke a paired peer server, disconnect active tunnels (4401), and fail-closed pending links (host-only)",
		Args:  cobra.ExactArgs(1),
		RunE: rt.Run(hint, func(cmd *cobra.Command, args []string) error {
			peerRef := strings.TrimSpace(args[0])
			if err := clictx.Check(
				clictx.Required("peer", peerRef),
				clictx.NoControl("peer", peerRef),
			); err != nil {
				return err
			}
			return rt.ExecSimpleMutation(cmd, hint, clictx.MutationSpec{
				Method:      http.MethodDelete,
				Path:        "/v1/peers/" + peerRef,
				HostOnlyCmd: "ello peer revoke",
			}, func(client *api.Client, _ clictx.CallerContext) (any, error) {
				return client.RevokePeer(cmd.Context(), &api.RevokePeerRequest{
					PeerId: peerRef,
				})
			})
		}),
	}
}

func newPeerAllowCmd(rt *clictx.Runtime) *cobra.Command {
	var (
		botRef string
		policy string
	)
	const hint = "ello peer allow <peer> [--bot <bot>] --policy <always_allow|ask|deny> [--dry-run]"
	cmd := &cobra.Command{
		Use:   "allow <peer>",
		Short: "Configure inbound trust policy (always_allow, ask, or deny) for a paired peer (host-only)",
		Args:  cobra.ExactArgs(1),
		RunE: rt.Run(hint, func(cmd *cobra.Command, args []string) error {
			peerRef := strings.TrimSpace(args[0])
			normPolicy := strings.ToLower(strings.TrimSpace(policy))
			if err := clictx.Check(
				clictx.Required("peer", peerRef),
				clictx.NoControl("peer", peerRef),
				clictx.NoControl("--bot", botRef),
				clictx.RequiredOneOf("--policy", normPolicy, validPeerPolicies),
			); err != nil {
				return err
			}
			req := &api.SetPeerAllowanceRequest{
				PeerId: peerRef,
				Bot:    api.NonEmptyPtr(botRef),
				Policy: normPolicy,
			}
			return rt.ExecSimpleMutation(cmd, hint, clictx.MutationSpec{
				Method:      http.MethodPost,
				Path:        "/v1/peers/" + peerRef + "/allowances",
				Body:        req,
				HostOnlyCmd: "ello peer allow",
			}, func(client *api.Client, _ clictx.CallerContext) (any, error) {
				return client.SetPeerAllowance(cmd.Context(), req)
			})
		}),
	}
	cmd.Flags().StringVar(&botRef, "bot", "", "Local Bot ID or name (omit or pass '*' for all local Bots)")
	cmd.Flags().StringVar(&policy, "policy", "", "Inbound policy: always_allow|ask|deny (required)")
	return cmd
}
