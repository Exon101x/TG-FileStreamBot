package main

import (
	"fmt"

	"EverythingSuckz/fsb/pkg/qrlogin"

	"github.com/spf13/cobra"
)

var sessionCmd = &cobra.Command{
	Use:                "session",
	Short:              "Generate a string session.",
	DisableSuggestions: false,
	RunE:               generateSession,
}

func init() {
	sessionCmd.Flags().StringP("login-type", "T", "qr", "The login type to use. Can be either 'qr' or 'phone'")
	sessionCmd.Flags().Int32P("api-id", "I", 0, "The API ID to use for the session (required).")
	sessionCmd.Flags().StringP("api-hash", "H", "", "The API hash to use for the session (required).")
	_ = sessionCmd.MarkFlagRequired("api-id")
	_ = sessionCmd.MarkFlagRequired("api-hash")
}

func generateSession(cmd *cobra.Command, args []string) error {
	loginType, err := cmd.Flags().GetString("login-type")
	if err != nil {
		return err
	}
	apiId, err := cmd.Flags().GetInt32("api-id")
	if err != nil {
		return err
	}
	apiHash, err := cmd.Flags().GetString("api-hash")
	if err != nil {
		return err
	}
	if loginType == "qr" {
		return qrlogin.GenerateQRSession(int(apiId), apiHash)
	}
	if loginType == "phone" {
		return fmt.Errorf("phone session is not implemented yet")
	}
	return fmt.Errorf("invalid login type %q: use 'qr' or 'phone'", loginType)
}
