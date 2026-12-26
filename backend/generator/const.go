package generator

import "time"

type pinnedArchive struct {
	cacheDirectoryName string
	version            string
	assetName          string
	releaseURL         string
	sha256             string
}

const (
	steamAuthenticationEndpoint = "https://api.steampowered.com/IAuthenticationService/"

	steamSettingsDirectoryName    = "steam_settings"
	sentinelBackupSuffix          = ".sentinel.bak"
	sentinelTemporaryBackupSuffix = sentinelBackupSuffix + ".temp"

	gseForkToolsExecutablePath = "generate_emu_config/generate_emu_config"
	gseOutputDirectoryName     = "_OUTPUT"
	gseTokenFilename           = "refresh_tokens.json"
	tempDirName                = "temp"
	generatorTimeout           = 5 * time.Minute
)

var (
	// qrApprovalTimeout is mutable only to keep timeout tests fast.
	qrApprovalTimeout = 5 * time.Minute

	gseForkToolsAsset = pinnedArchive{
		cacheDirectoryName: "gse-fork-tools",
		version:            "2026_12_26",
		assetName:          "generate_emu_config-linux-x64.tar.bz2",
		releaseURL:         "https://github.com/alex47exe/gse_fork_tools/releases/download/2026_12_26/generate_emu_config-linux-x64.tar.bz2",
		sha256:             "22a221d801972fe4e2e647c152ae1d74b78ffe83eb6b7c48dbe90b6dddf063fd",
	}

	gbeForkDLLAsset = pinnedArchive{
		cacheDirectoryName: "gbe-fork",
		version:            "release-2026_09_27",
		assetName:          "emu-win-release-vs22.7z",
		releaseURL:         "https://github.com/Detanup01/gbe_fork/releases/download/release-2026_09_27/emu-win-release-vs22.7z",
		sha256:             "300186c34f49a9ea75b33ce2af299267cc1dad0225cf45e81a229578d4e11c85",
	}

	gbeForkDLLMembers = []string{
		"release/experimental/x86/steam_api.dll",
		"release/experimental/x64/steam_api64.dll",
		"release/steamclient_experimental/steamclient.dll",
		"release/steamclient_experimental/steamclient64.dll",
	}
)
