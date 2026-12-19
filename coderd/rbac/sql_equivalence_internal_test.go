package rbac

import (
	"context"
	"database/sql"
	"encoding/json"
	"fmt"
	"net/url"
	"os"
	"path/filepath"
	"testing"

	"github.com/google/uuid"
	// Registers the "postgres" database/sql driver.
	_ "github.com/lib/pq"
	"github.com/prometheus/client_golang/prometheus"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/coder/coder/v2/coderd/rbac/policy"
	"github.com/coder/coder/v2/coderd/rbac/regosql"
	"github.com/coder/coder/v2/coderd/rbac/regosql/sqltypes"
	"github.com/coder/coder/v2/testutil"
)

// sqlEquivalenceACLShape is how a converter expects ACL entries to be stored.
type sqlEquivalenceACLShape int

const (
	// sqlEquivalenceACLActions stores {"<id>": ["<action>"]}.
	sqlEquivalenceACLActions sqlEquivalenceACLShape = iota
	// sqlEquivalenceACLPermissions stores {"<id>": {"permissions": ["<action>"]}}.
	sqlEquivalenceACLPermissions
)

// sqlEquivalenceConfig pairs a SQL converter with the resource type and table
// alias its production query uses.
type sqlEquivalenceConfig struct {
	name       string
	objectType string
	// alias is the table name the converter qualifies columns with.
	alias   string
	acl     sqlEquivalenceACLShape
	convert func() regosql.ConvertConfig
}

type sqlEquivalenceRow struct {
	id uuid.UUID
	// org is nil for an orgless row, stored as NULL.
	org *uuid.UUID
	// owner is nil for a row without an owner, stored as NULL.
	owner    *uuid.UUID
	userACL  map[uuid.UUID][]policy.Action
	groupACL map[uuid.UUID][]policy.Action
}

// sqlEquivalenceRecord is one row of the jsonb_to_recordset fixture. The
// column types match the production schema: UUID identifiers and JSONB ACLs.
type sqlEquivalenceRecord struct {
	RowIndex       int             `json:"row_index"`
	ID             uuid.UUID       `json:"id"`
	OrganizationID *uuid.UUID      `json:"organization_id"`
	OwnerID        *uuid.UUID      `json:"owner_id"`
	InitiatorID    *uuid.UUID      `json:"initiator_id"`
	GroupACL       json.RawMessage `json:"group_acl"`
	UserACL        json.RawMessage `json:"user_acl"`
}

// TestSQLFilterEquivalence checks that the SQL filters compiled from the
// native authorizer select the same rows in PostgreSQL as the filters
// compiled from the Rego authorizer. Every filter runs against the same
// fixture, so a difference in NULL handling, casts, JSONB operators, or
// precedence shows up as a different row set.
func TestSQLFilterEquivalence(t *testing.T) {
	t.Parallel()

	var (
		nativeAuthz Authorizer = NewAuthorizer(prometheus.NewRegistry())
		regoAuthz   Authorizer = newRegoAuthorizer(prometheus.NewRegistry())
	)
	db := sqlEquivalenceDB(t)

	var (
		me         = uuid.MustParse("00000000-0000-4000-8000-0000000005e1")
		other      = uuid.MustParse("00000000-0000-4000-8000-0000000005e2")
		group      = uuid.MustParse("00000000-0000-4000-8000-0000000005e3")
		otherGroup = uuid.MustParse("00000000-0000-4000-8000-0000000005e4")
		orgA       = uuid.MustParse("00000000-0000-4000-8000-0000000005a1")
		// No subject is a member of orgB.
		orgB    = uuid.MustParse("00000000-0000-4000-8000-0000000005b2")
		nilOrg  = uuid.Nil
		read    = []policy.Action{policy.ActionRead}
		update  = []policy.Action{policy.ActionUpdate}
		all     = []policy.Action{policy.WildcardSymbol}
		actions = []policy.Action{policy.ActionRead, policy.ActionUpdate, policy.ActionDelete}
	)

	rows := []sqlEquivalenceRow{
		{org: &orgA, owner: &me},
		{org: &orgA, owner: &other},
		{org: &orgB, owner: &me},
		{org: &orgB, owner: &other},
		{org: &orgA, owner: &other, userACL: map[uuid.UUID][]policy.Action{me: read}},
		{org: &orgA, owner: &other, userACL: map[uuid.UUID][]policy.Action{me: all}},
		{org: &orgA, owner: &other, userACL: map[uuid.UUID][]policy.Action{me: update}},
		{org: &orgA, owner: &other, groupACL: map[uuid.UUID][]policy.Action{group: read}},
		// The Everyone group of an organization uses the organization ID.
		{org: &orgA, owner: &other, groupACL: map[uuid.UUID][]policy.Action{orgA: read}},
		// ACL grants apply only to members of the object's organization.
		{org: &orgB, owner: &other, userACL: map[uuid.UUID][]policy.Action{me: read}, groupACL: map[uuid.UUID][]policy.Action{orgB: read}},
		{org: &orgA, owner: &other, userACL: map[uuid.UUID][]policy.Action{other: all}, groupACL: map[uuid.UUID][]policy.Action{otherGroup: all}},
		{org: nil, owner: &me},
		{org: nil, owner: &other},
		{org: nil, owner: &other, userACL: map[uuid.UUID][]policy.Action{me: read}},
		{org: &nilOrg, owner: &me},
		{org: &orgA, owner: nil},
		{org: &orgA, owner: nil, groupACL: map[uuid.UUID][]policy.Action{orgA: all}},
		// The subject's own user row, for converters that use the ID as owner.
		{id: me, org: nil, owner: &me},
	}
	rowIDs := make([]uuid.UUID, len(rows))
	for i := range rows {
		if rows[i].id == uuid.Nil {
			rows[i].id = uuid.MustParse(fmt.Sprintf("00000000-0000-4000-8000-%012d", i+1))
		}
		rowIDs[i] = rows[i].id
	}

	withConverter := func(converter func() *sqltypes.VariableConverter) func() regosql.ConvertConfig {
		return func() regosql.ConvertConfig {
			return regosql.ConvertConfig{VariableConverter: converter()}
		}
	}
	configs := []sqlEquivalenceConfig{
		{name: "WithACL", objectType: ResourceWorkspace.Type, alias: "objects", acl: sqlEquivalenceACLActions, convert: ConfigWithACL},
		{name: "Workspaces", objectType: ResourceWorkspace.Type, alias: "workspaces", acl: sqlEquivalenceACLPermissions, convert: ConfigWorkspaces},
		{name: "Templates", objectType: ResourceTemplate.Type, alias: "t", acl: sqlEquivalenceACLActions, convert: withConverter(regosql.TemplateConverter)},
		// ConfigChats picks one of the two chat converters from the global
		// ChatACLDisabled flag. Both are listed directly so this parallel test
		// does not toggle global state.
		{name: "ChatsACLEnabled", objectType: ResourceChat.Type, alias: "chats_expanded", acl: sqlEquivalenceACLPermissions, convert: withConverter(regosql.ChatConverter)},
		{name: "ChatsACLDisabled", objectType: ResourceChat.Type, alias: "chats_expanded", acl: sqlEquivalenceACLPermissions, convert: withConverter(regosql.ChatNoACLConverter)},
		{name: "ChatModelConfigs", objectType: ResourceChatModelConfig.Type, alias: "cmc", acl: sqlEquivalenceACLPermissions, convert: ConfigChatModelConfigs},
		{name: "NoACL", objectType: ResourceChatAutomation.Type, alias: "chat_automations", acl: sqlEquivalenceACLActions, convert: withConverter(regosql.NoACLConverter)},
		{name: "Users", objectType: ResourceUser.Type, alias: "users", acl: sqlEquivalenceACLActions, convert: withConverter(regosql.UserConverter)},
		{name: "AuditLogs", objectType: ResourceAuditLog.Type, alias: "audit_logs", acl: sqlEquivalenceACLActions, convert: withConverter(regosql.AuditLogConverter)},
		{name: "AIBridgeInterceptions", objectType: ResourceAibridgeInterception.Type, alias: "aibridge_interceptions", acl: sqlEquivalenceACLActions, convert: withConverter(regosql.AIBridgeInterceptionConverter)},
	}

	memberRoles := func(extra ...Role) Roles {
		return append(Roles{
			must(RoleByName(RoleMember())),
			orgMemberRole(orgA),
			must(RoleByName(ScopedRoleOrgWorkspaceAccess(orgA))),
			must(RoleByName(ScopedRoleAgentsAccess(orgA))),
		}, extra...)
	}
	ownerRoles := func() Roles {
		return Roles{must(RoleByName(RoleOwner())), must(RoleByName(RoleMember()))}
	}
	scopeAll := must(ExpandScope(ScopeAll))
	allowListScope := func(name string, allowList []AllowListElement) Scope {
		return Scope{
			Role: Role{
				Identifier: RoleIdentifier{Name: name},
				Site: Permissions(map[string][]policy.Action{
					ResourceWildcard.Type: {policy.WildcardSymbol},
				}),
				User:    []Permission{},
				ByOrgID: map[string]OrgPermissions{},
			},
			AllowIDList: allowList,
		}
	}
	// Each resource type allows two fixture rows by ID. Templates are also
	// allowed by a typed wildcard, which removes the ID restriction.
	typedAllowList := []AllowListElement{
		{Type: ResourceUser.Type, ID: me.String()},
		{Type: ResourceTemplate.Type, ID: policy.WildcardSymbol},
	}
	for _, c := range configs {
		typedAllowList = append(typedAllowList,
			AllowListElement{Type: c.objectType, ID: rowIDs[0].String()},
			AllowListElement{Type: c.objectType, ID: rowIDs[4].String()},
		)
	}
	typedAllowListScope := allowListScope("sql-equivalence-typed-allow-list", typedAllowList)
	wildcardTypeAllowListScope := allowListScope("sql-equivalence-wildcard-type-allow-list", []AllowListElement{
		{Type: policy.WildcardSymbol, ID: rowIDs[0].String()},
		{Type: policy.WildcardSymbol, ID: rowIDs[4].String()},
		{Type: policy.WildcardSymbol, ID: rowIDs[7].String()},
	})
	workspaceReadScope := must(ExpandScope(ScopeName(fmt.Sprintf("%s:%s", ResourceWorkspace.Type, policy.ActionRead))))

	subjects := []struct {
		name    string
		subject Subject
	}{
		{name: "SiteOwner", subject: Subject{ID: me.String(), Roles: ownerRoles(), Groups: []string{}, Scope: scopeAll}},
		{name: "Member", subject: Subject{ID: me.String(), Roles: memberRoles(), Groups: []string{group.String()}, Scope: scopeAll}},
		{name: "MemberWithoutOrg", subject: Subject{ID: me.String(), Roles: Roles{must(RoleByName(RoleMember()))}, Groups: []string{group.String()}, Scope: scopeAll}},
		{name: "OrgAdmin", subject: Subject{ID: me.String(), Roles: memberRoles(must(RoleByName(ScopedRoleOrgAdmin(orgA)))), Groups: []string{}, Scope: scopeAll}},
		{name: "OrgAuditor", subject: Subject{ID: me.String(), Roles: memberRoles(must(RoleByName(ScopedRoleOrgAuditor(orgA)))), Groups: []string{}, Scope: scopeAll}},
		{name: "SiteAuditor", subject: Subject{ID: me.String(), Roles: Roles{must(RoleByName(RoleAuditor())), must(RoleByName(RoleMember()))}, Groups: []string{}, Scope: scopeAll}},
		{name: "NoRoles", subject: Subject{ID: me.String(), Roles: Roles{}, Groups: []string{}, Scope: scopeAll}},
		{name: "OwnerTypedAllowList", subject: Subject{ID: me.String(), Roles: ownerRoles(), Groups: []string{}, Scope: typedAllowListScope}},
		{name: "MemberWildcardTypeAllowList", subject: Subject{ID: me.String(), Roles: memberRoles(), Groups: []string{group.String()}, Scope: wildcardTypeAllowListScope}},
		{name: "MemberWorkspaceReadScope", subject: Subject{ID: me.String(), Roles: memberRoles(), Groups: []string{group.String()}, Scope: workspaceReadScope}},
	}

	for _, c := range configs {
		t.Run(c.name, func(t *testing.T) {
			t.Parallel()
			ctx := testutil.Context(t, testutil.WaitLong)
			records := sqlEquivalenceRecords(t, rows, c.acl)

			// selectedSubset guards against a fixture the filters cannot
			// distinguish, where both sides agree only because every filter
			// selects all rows or none.
			selectedSubset := false
			for _, s := range subjects {
				for _, action := range actions {
					desc := fmt.Sprintf("subject=%s action=%s type=%s", s.name, action, c.objectType)
					regoFilter, regoRows := sqlEquivalenceSelect(ctx, t, db, regoAuthz, s.subject, action, c, records, "rego "+desc)
					nativeFilter, nativeRows := sqlEquivalenceSelect(ctx, t, db, nativeAuthz, s.subject, action, c, records, "native "+desc)
					assert.Equal(t, regoRows, nativeRows,
						"%s: selected rows differ\nrego filter:   %s\nnative filter: %s", desc, regoFilter, nativeFilter)
					if len(regoRows) > 0 && len(regoRows) < len(rows) {
						selectedSubset = true
					}
				}
			}
			assert.True(t, selectedSubset, "no Rego filter selected a strict subset of the fixture rows")
		})
	}
}

// sqlEquivalenceSelect compiles the subject's filter with authz and returns
// the filter and the fixture rows it selects.
func sqlEquivalenceSelect(ctx context.Context, t *testing.T, db *sql.DB, authz Authorizer, subject Subject, action policy.Action, c sqlEquivalenceConfig, records, desc string) (string, []int) {
	t.Helper()

	prepared, err := authz.Prepare(ctx, subject, action, c.objectType)
	require.NoError(t, err, "%s: prepare", desc)
	filter, err := prepared.CompileToSQL(ctx, c.convert())
	require.NoError(t, err, "%s: compile to SQL", desc)

	// Production queries insert the filter as a parenthesized WHERE
	// condition, see insertAuthorizedFilter in coderd/database.
	// #nosec G201: Only fixed table aliases and compiler output are SQL. Rows use $1.
	query := fmt.Sprintf(`SELECT %[1]s.row_index
FROM jsonb_to_recordset($1::jsonb) AS %[1]s(
	row_index integer,
	id uuid,
	organization_id uuid,
	owner_id uuid,
	initiator_id uuid,
	group_acl jsonb,
	user_acl jsonb
)
WHERE (%[2]s)
ORDER BY 1`, c.alias, filter)

	result, err := db.QueryContext(ctx, query, records)
	require.NoError(t, err, "%s: query with filter %s", desc, filter)
	defer result.Close()

	selected := []int{}
	for result.Next() {
		var index int
		require.NoError(t, result.Scan(&index), "%s: scan", desc)
		selected = append(selected, index)
	}
	require.NoError(t, result.Err(), "%s: rows with filter %s", desc, filter)
	return filter, selected
}

func sqlEquivalenceRecords(t *testing.T, rows []sqlEquivalenceRow, shape sqlEquivalenceACLShape) string {
	t.Helper()

	records := make([]sqlEquivalenceRecord, 0, len(rows))
	for i, r := range rows {
		records = append(records, sqlEquivalenceRecord{
			RowIndex:       i,
			ID:             r.id,
			OrganizationID: r.org,
			OwnerID:        r.owner,
			InitiatorID:    r.owner,
			GroupACL:       sqlEquivalenceACL(t, r.groupACL, shape),
			UserACL:        sqlEquivalenceACL(t, r.userACL, shape),
		})
	}
	data, err := json.Marshal(records)
	require.NoError(t, err)
	return string(data)
}

func sqlEquivalenceACL(t *testing.T, acl map[uuid.UUID][]policy.Action, shape sqlEquivalenceACLShape) json.RawMessage {
	t.Helper()

	entries := make(map[string]any, len(acl))
	for id, actions := range acl {
		switch shape {
		case sqlEquivalenceACLActions:
			entries[id.String()] = actions
		case sqlEquivalenceACLPermissions:
			entries[id.String()] = map[string][]policy.Action{"permissions": actions}
		default:
			t.Fatalf("unknown ACL shape %d", shape)
		}
	}
	data, err := json.Marshal(entries)
	require.NoError(t, err)
	return data
}

// sqlEquivalenceDB connects to the PostgreSQL server that dbtestutil uses,
// with the same socket variables and local defaults but without its container
// fallback. dbtestutil imports coderd/database, which imports this package, so
// this test cannot use it. The queries read only from jsonb_to_recordset and
// create no objects, so the test connects to the default database instead of
// cloning one.
func sqlEquivalenceDB(t *testing.T) *sql.DB {
	t.Helper()

	host := "127.0.0.1"
	if dir := os.Getenv("CODER_TEST_PG_SOCKET_DIR"); dir != "" {
		host = dir
	} else if root := os.Getenv("PG_SOCKETS"); root != "" {
		// Every PG_SOCKETS pool has worker 0. The test needs no worker of
		// its own because it changes nothing on the server.
		host = filepath.Join(root, "0")
	}
	dsn := url.URL{
		Scheme:   "postgres",
		User:     url.UserPassword("postgres", "postgres"),
		Host:     "127.0.0.1:5432",
		Path:     "/postgres",
		RawQuery: "sslmode=disable",
	}
	if filepath.IsAbs(host) {
		dsn.Host = ""
		dsn.RawQuery = url.Values{"host": {host}, "port": {"5432"}, "sslmode": {"disable"}}.Encode()
	}

	db, err := sql.Open("postgres", dsn.String())
	require.NoError(t, err)
	t.Cleanup(func() { _ = db.Close() })

	ctx := testutil.Context(t, testutil.WaitShort)
	require.NoError(t, db.PingContext(ctx),
		"connect to PostgreSQL at %s; start one with `make test-postgres-docker`", host)
	return db
}
