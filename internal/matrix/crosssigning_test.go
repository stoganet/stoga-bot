package matrix

import (
	"context"
	"errors"
	"slices"
	"testing"

	"github.com/rs/zerolog"
	"maunium.net/go/mautrix/crypto/ssss"
)

type fakeCrossSigning struct {
	hasKeys   bool
	signed    bool
	unlockErr error
	steps     []string
}

func (f *fakeCrossSigning) status(context.Context) (bool, bool, error) {
	return f.hasKeys, f.signed, nil
}

func (f *fakeCrossSigning) unlockStorage(context.Context, string) (*ssss.Key, error) {
	f.steps = append(f.steps, "unlock")
	if f.unlockErr != nil {
		return nil, f.unlockErr
	}
	return &ssss.Key{}, nil
}

func (f *fakeCrossSigning) createKeys(context.Context, string, string) error {
	f.steps = append(f.steps, "create")
	return nil
}

func (f *fakeCrossSigning) fetchKeys(context.Context, *ssss.Key) error {
	f.steps = append(f.steps, "fetch")
	return nil
}

func (f *fakeCrossSigning) signDevice(context.Context) error {
	f.steps = append(f.steps, "sign")
	return nil
}

func TestEnsureCrossSigning(t *testing.T) {
	t.Parallel()
	tests := []struct {
		name      string
		hasKeys   bool
		signed    bool
		unlockErr error
		wantSteps []string
		wantErr   bool
	}{
		{name: "already signed", hasKeys: true, signed: true},
		{name: "first start", unlockErr: ssss.ErrNoDefaultKeyID, wantSteps: []string{"unlock", "create", "sign"}},
		{name: "new device", hasKeys: true, wantSteps: []string{"unlock", "fetch", "sign"}},
		{name: "keys but no secret storage", hasKeys: true, unlockErr: ssss.ErrNoDefaultKeyID, wantSteps: []string{"unlock"}, wantErr: true},
		{name: "wrong passphrase", hasKeys: true, unlockErr: errors.New("incorrect passphrase"), wantSteps: []string{"unlock"}, wantErr: true},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			t.Parallel()
			cs := &fakeCrossSigning{hasKeys: tt.hasKeys, signed: tt.signed, unlockErr: tt.unlockErr}

			err := ensureCrossSigning(t.Context(), cs, "password", "passphrase", zerolog.Nop())

			if (err != nil) != tt.wantErr {
				t.Errorf("ensureCrossSigning() error = %v, want error %v", err, tt.wantErr)
			}
			if !slices.Equal(cs.steps, tt.wantSteps) {
				t.Errorf("steps = %v, want %v", cs.steps, tt.wantSteps)
			}
		})
	}
}
