package packager

import (
	"bufio"
	"fmt"
	"os"
	"strings"
)

// BrewfileItem represents a single item in a Brewfile
type BrewfileItem struct {
	Type    string // "tap", "brew", "cask", "mas"
	Name    string // package name
	RawLine string // original line from Brewfile
}

// ParseBrewfile parses a Brewfile and returns individual items
func ParseBrewfile(brewfilePath string) ([]BrewfileItem, error) {
	file, err := os.Open(brewfilePath)
	if err != nil {
		return nil, fmt.Errorf("failed to open Brewfile: %w", err)
	}
	defer file.Close()

	var items []BrewfileItem
	scanner := bufio.NewScanner(file)

	for scanner.Scan() {
		line := scanner.Text()
		trimmed := strings.TrimSpace(line)

		// Skip empty lines and comments
		if trimmed == "" || strings.HasPrefix(trimmed, "#") {
			continue
		}

		// Parse the line
		item := parseBrewfileLine(trimmed)
		if item != nil {
			items = append(items, *item)
		}
	}

	if err := scanner.Err(); err != nil {
		return nil, fmt.Errorf("failed to read Brewfile: %w", err)
	}

	return items, nil
}

// parseBrewfileLine parses a single Brewfile line such as
//
//	brew "foo", restart_service: true
//	cask "visual-studio-code"
//	mas "Final Cut Pro", id: 424389933
//
// The name is the first (possibly quoted) argument; quoted names may contain
// spaces and are followed by an optional comma and options.
func parseBrewfileLine(line string) *BrewfileItem {
	parts := strings.Fields(line)
	if len(parts) < 2 {
		return nil
	}

	itemType := parts[0]
	if itemType != "tap" && itemType != "brew" && itemType != "cask" && itemType != "mas" {
		return nil
	}

	rest := strings.TrimSpace(line[len(itemType):])
	var name string
	if q := rest[0]; q == '"' || q == '\'' {
		if end := strings.IndexByte(rest[1:], q); end >= 0 {
			name = rest[1 : 1+end]
		} else {
			name = strings.Trim(rest, `"'`)
		}
	} else {
		name = strings.TrimSuffix(strings.Fields(rest)[0], ",")
	}
	name = strings.TrimSpace(name)
	if name == "" {
		return nil
	}

	return &BrewfileItem{
		Type:    itemType,
		Name:    name,
		RawLine: line,
	}
}

// CreateFilteredBrewfile creates a new Brewfile with only selected items
func CreateFilteredBrewfile(items []BrewfileItem, outputPath string) error {
	file, err := os.Create(outputPath)
	if err != nil {
		return fmt.Errorf("failed to create Brewfile: %w", err)
	}
	defer file.Close()

	writer := bufio.NewWriter(file)
	for _, item := range items {
		if _, err := writer.WriteString(item.RawLine + "\n"); err != nil {
			return fmt.Errorf("failed to write to Brewfile: %w", err)
		}
	}
	if err := writer.Flush(); err != nil {
		return fmt.Errorf("failed to write to Brewfile: %w", err)
	}
	return nil
}

// FormatBrewfileItem creates a display label for a Brewfile item
func FormatBrewfileItem(item BrewfileItem) string {
	var icon string
	switch item.Type {
	case "tap":
		icon = "🚰"
	case "brew":
		icon = "🍺"
	case "cask":
		icon = "📦"
	case "mas":
		icon = "🏪"
	default:
		icon = "  "
	}

	return fmt.Sprintf("%s %s", icon, item.Name)
}
