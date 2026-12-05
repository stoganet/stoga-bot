package matrix

import (
	"context"
	"errors"
	"fmt"

	"github.com/rs/zerolog"
	"maunium.net/go/mautrix/crypto"
	"maunium.net/go/mautrix/crypto/ssss"
)

func ensureCrossSigning(ctx context.Context, mach *crypto.OlmMachine, password, passphrase string, log zerolog.Logger) error {
	hasKeys, signed, err := mach.GetOwnVerificationStatus(ctx)
	if err != nil {
		return fmt.Errorf("check device: %w", err)
	}
	if hasKeys && signed {
		return nil
	}
	keyID, keyData, err := mach.SSSS.GetDefaultKeyData(ctx)
	switch {
	case errors.Is(err, ssss.ErrNoDefaultKeyID) && hasKeys:
		// New keys would replace the account's identity and void everyone's trust in it.
		return errors.New("account has cross-signing keys but no secret storage; reset cross-signing by hand")
	case errors.Is(err, ssss.ErrNoDefaultKeyID):
		if _, _, err := mach.GenerateAndUploadCrossSigningKeysWithPassword(ctx, password, passphrase); err != nil {
			return fmt.Errorf("create keys: %w", err)
		}
		log.Info().Msg("created cross-signing keys")
	case err != nil:
		return fmt.Errorf("read secret storage: %w", err)
	default:
		key, err := keyData.VerifyPassphrase(keyID, passphrase)
		if err != nil {
			return fmt.Errorf("unlock secret storage: %w", err)
		}
		if err := mach.FetchCrossSigningKeysFromSSSS(ctx, key); err != nil {
			return fmt.Errorf("fetch keys: %w", err)
		}
	}
	if err := mach.SignOwnDevice(ctx, mach.OwnIdentity()); err != nil {
		return fmt.Errorf("sign device: %w", err)
	}
	if err := mach.SignOwnMasterKey(ctx); err != nil {
		return fmt.Errorf("sign master key: %w", err)
	}
	log.Info().Msg("device cross-signed")
	return nil
}
