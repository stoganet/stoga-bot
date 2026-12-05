package matrix

import (
	"context"
	"errors"
	"fmt"

	"github.com/rs/zerolog"
	"maunium.net/go/mautrix/crypto"
	"maunium.net/go/mautrix/crypto/ssss"
)

// crossSigning holds the steps ensureCrossSigning takes, so tests can check which ones run.
type crossSigning interface {
	status(ctx context.Context) (hasKeys, signed bool, err error)
	// unlockStorage returns ssss.ErrNoDefaultKeyID when the account has no secret storage.
	unlockStorage(ctx context.Context, passphrase string) (*ssss.Key, error)
	createKeys(ctx context.Context, password, passphrase string) error
	fetchKeys(ctx context.Context, key *ssss.Key) error
	signDevice(ctx context.Context) error
}

type olmCrossSigning struct {
	mach *crypto.OlmMachine
}

func (o olmCrossSigning) status(ctx context.Context) (bool, bool, error) {
	return o.mach.GetOwnVerificationStatus(ctx)
}

func (o olmCrossSigning) unlockStorage(ctx context.Context, passphrase string) (*ssss.Key, error) {
	keyID, keyData, err := o.mach.SSSS.GetDefaultKeyData(ctx)
	if err != nil {
		return nil, err
	}
	return keyData.VerifyPassphrase(keyID, passphrase)
}

func (o olmCrossSigning) createKeys(ctx context.Context, password, passphrase string) error {
	_, _, err := o.mach.GenerateAndUploadCrossSigningKeysWithPassword(ctx, password, passphrase)
	return err
}

func (o olmCrossSigning) fetchKeys(ctx context.Context, key *ssss.Key) error {
	return o.mach.FetchCrossSigningKeysFromSSSS(ctx, key)
}

func (o olmCrossSigning) signDevice(ctx context.Context) error {
	if err := o.mach.SignOwnDevice(ctx, o.mach.OwnIdentity()); err != nil {
		return fmt.Errorf("sign device: %w", err)
	}
	if err := o.mach.SignOwnMasterKey(ctx); err != nil {
		return fmt.Errorf("sign master key: %w", err)
	}
	return nil
}

func ensureCrossSigning(ctx context.Context, cs crossSigning, password, passphrase string, log zerolog.Logger) error {
	hasKeys, signed, err := cs.status(ctx)
	if err != nil {
		return fmt.Errorf("check device: %w", err)
	}
	if hasKeys && signed {
		return nil
	}
	key, err := cs.unlockStorage(ctx, passphrase)
	switch {
	case errors.Is(err, ssss.ErrNoDefaultKeyID) && hasKeys:
		// New keys would replace the account's identity and void everyone's trust in it.
		return errors.New("account has cross-signing keys but no secret storage; reset cross-signing by hand")
	case errors.Is(err, ssss.ErrNoDefaultKeyID):
		if err := cs.createKeys(ctx, password, passphrase); err != nil {
			return fmt.Errorf("create keys: %w", err)
		}
		log.Info().Msg("created cross-signing keys")
	case err != nil:
		return fmt.Errorf("unlock secret storage: %w", err)
	default:
		if err := cs.fetchKeys(ctx, key); err != nil {
			return fmt.Errorf("fetch keys: %w", err)
		}
	}
	if err := cs.signDevice(ctx); err != nil {
		return err
	}
	log.Info().Msg("device cross-signed")
	return nil
}
