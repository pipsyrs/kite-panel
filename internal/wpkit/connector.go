package wpkit

import (
	"archive/zip"
	"bytes"
	_ "embed"
	"strings"
	"sync"
)

// The connector is the plugin that lets the panel manage a WordPress on another server.
const (
	ConnectorVersion = "1.0.0" // raise it with every change of the plugin or the shared PHP
	ConnectorFile    = "kitepanel-connector/kitepanel-connector.php"
)

//go:embed connector.php
var connectorSrc string

// ConnectorPHP is the plugin: one file.
var ConnectorPHP = sync.OnceValue(func() string {
	return strings.NewReplacer("%VERSION%", ConnectorVersion, "%INFO%", InfoPHP, "%OP%", OpPHP, "%DATABASE%", DatabasePHP).Replace(connectorSrc)
})

// ConnectorZip is the plugin as WordPress installs it.
func ConnectorZip() ([]byte, error) {
	var b bytes.Buffer
	z := zip.NewWriter(&b)
	w, err := z.Create(ConnectorFile)
	if err != nil {
		return nil, err
	}
	if _, err := w.Write([]byte(ConnectorPHP())); err != nil {
		return nil, err
	}
	if err := z.Close(); err != nil {
		return nil, err
	}
	return b.Bytes(), nil
}
