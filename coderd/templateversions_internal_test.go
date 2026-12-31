package coderd

import (
	"testing"

	"github.com/google/uuid"
	"github.com/lib/pq"
	"github.com/stretchr/testify/require"
	"go.uber.org/mock/gomock"
	"golang.org/x/xerrors"

	"github.com/coder/coder/v2/coderd/database"
	"github.com/coder/coder/v2/coderd/database/dbmock"
	"github.com/coder/coder/v2/codersdk"
	"github.com/coder/coder/v2/testutil"
)

func TestInsertTemplateVersionRetries(t *testing.T) {
	t.Parallel()

	nameCollision := xerrors.Errorf("execute transaction: %w", &pq.Error{
		Code:       "23505",
		Constraint: string(database.UniqueTemplateVersionsTemplateIDNameKey),
	})
	otherCollision := &pq.Error{Code: "23505", Constraint: string(database.UniqueTemplateVersionsPkey)}
	otherError := xerrors.New("database unavailable")
	for _, tt := range []struct {
		name        string
		versionName string
		txErrors    []error
	}{
		{name: "GeneratedNameRetries", txErrors: []error{nameCollision, nil}},
		{name: "GeneratedNameLimit", txErrors: []error{nameCollision, nameCollision, nameCollision}},
		{name: "ExplicitNameDoesNotRetry", versionName: "release", txErrors: []error{nameCollision}},
		{name: "OtherConstraintDoesNotRetry", txErrors: []error{otherCollision}},
		{name: "OtherErrorStopsRetries", txErrors: []error{nameCollision, otherError}},
	} {
		t.Run(tt.name, func(t *testing.T) {
			t.Parallel()
			req := codersdk.CreateTemplateVersionRequest{Name: tt.versionName, TemplateID: uuid.New()}
			db := dbmock.NewMockStore(gomock.NewController(t))
			attempt := 0
			db.EXPECT().InTx(gomock.Any(), gomock.Any()).Times(len(tt.txErrors)).DoAndReturn(
				func(_ func(database.Store) error, _ *database.TxOptions) error {
					if tt.versionName == "" {
						require.NotEmpty(t, req.Name)
					} else {
						require.Equal(t, tt.versionName, req.Name)
					}
					err := tt.txErrors[attempt]
					attempt++
					return err
				},
			)

			_, _, _, err := insertTemplateVersion(
				t.Context(), db, testutil.Logger(t), uuid.New(), uuid.New(), uuid.New(), &req, nil, nil,
			)
			if wantErr := tt.txErrors[len(tt.txErrors)-1]; wantErr != nil {
				require.ErrorIs(t, err, wantErr)
			} else {
				require.NoError(t, err)
			}
		})
	}
}
