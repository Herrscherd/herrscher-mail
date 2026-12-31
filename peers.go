package mail

import (
	contracts "github.com/Herrscherd/herrscher-contracts"
)

const settingDrive = "drive"

func declaredPeers(settings contracts.PluginConfig) ([]contracts.ConnectorName, error) {
	calendar, err := parseCalendar(settings.Get(settingCalendar))
	if err != nil {
		return nil, err
	}
	drive, err := parseDrive(settings.Get(settingDrive))
	if err != nil {
		return nil, err
	}
	var names []contracts.ConnectorName
	for _, name := range []contracts.ConnectorName{calendar, drive} {
		if !name.IsZero() {
			names = append(names, name)
		}
	}
	return names, nil
}

func parseDrive(raw string) (contracts.ConnectorName, error) {
	if raw == "" {
		return contracts.ConnectorName{}, nil
	}
	name, err := contracts.ParseConnectorName(raw)
	if err != nil {
		return contracts.ConnectorName{}, ErrBadDrive
	}
	return name, nil
}
