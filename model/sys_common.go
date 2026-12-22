package model

type CommonModel struct {
	RuntimePath string
}

type APPModel struct {
	LogPath      string
	LogSaveName  string
	LogFileExt   string
	AppStorePath string
	AppsPath     string

	// image update awareness (see app-management.conf.sample). The webhook URL is file-config only.
	UpdateCheckEnabled  bool
	UpdateCheckInterval string
	UpdateNotifyWebhook string
	UpdateNotifyFormat  string
	UpdateStatePath     string
}

type ServerModel struct {
	AppStoreList []string `ini:"appstore,,allowshadow"`
}

type GlobalModel struct {
	OpenAIAPIKey string
}

type CasaOSGlobalVariables struct {
	AppChange bool
}
