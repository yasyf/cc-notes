//go:build darwin && !ccnotes_test

package cli

import (
	"context"
	"errors"

	"github.com/yasyf/cc-notes/internal/helperclient"
	"github.com/yasyf/cc-notes/internal/helperpackage"
)

func provisionRepositoryPlatform(ctx context.Context, root string) error {
	return helperpackage.Invoke(ctx, helperclient.VerbProvisionRepo, root)
}

func installServicePlatform(ctx context.Context) error {
	if err := helperpackage.EnsureCurrent(ctx); err != nil {
		return err
	}
	if err := helperpackage.Invoke(ctx, helperclient.VerbServiceInstall); err != nil {
		return err
	}
	return installServeService(ctx)
}

func uninstallServicePlatform(ctx context.Context) error {
	return errors.Join(
		uninstallServeService(ctx),
		helperpackage.Invoke(ctx, helperclient.VerbServiceUninstall),
	)
}
