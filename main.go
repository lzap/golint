package main

import (
	"archive/tar"
	"compress/gzip"
	"encoding/json"
	"fmt"
	"io"
	"log"
	"net/http"
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"strings"
)

const (
	githubRepo       = "golangci/golangci-lint"
	latestReleaseURL = "https://api.github.com/repos/golangci/golangci-lint/releases/latest"
	downloadURLTmpl  = "https://github.com/%s/releases/download/%s/golangci-lint-%s-%s-%s.tar.gz"
)

func main() {
	// Determine the version of golangci-lint to use.
	version := os.Getenv("GOLINT_VERSION")
	if version == "" || version == "latest" {
		log.Println("GOLINT_VERSION not set, fetching the latest version...")
		var err error
		version, err = getLatestVersion()
		if err != nil {
			log.Fatalf("❌ Failed to get the latest version: %v", err)
		}
		log.Printf("✅ Resolved latest version to %s", version)
	}

	// Determine the cache directory for storing binaries.
	cacheDir, err := getCacheDir()
	if err != nil {
		log.Fatalf("❌ Failed to determine cache directory: %v", err)
	}
	log.Printf("ℹ️ Using cache directory: %s", cacheDir)

	// Construct the full path to the expected linter binary.
	binaryPath := filepath.Join(cacheDir, version, "golangci-lint")

	// Check if the binary already exists in the cache.
	if _, err := os.Stat(binaryPath); os.IsNotExist(err) {
		log.Printf("🔍 Linter binary not found at %s. Starting setup...", binaryPath)
		if err := setupLinter(version, cacheDir); err != nil {
			log.Fatalf("❌ Failed to set up linter: %v", err)
		}
		log.Println("✅ Linter downloaded and extracted successfully.")
	} else {
		log.Printf("✅ Found cached linter binary at %s", binaryPath)
	}

	log.Printf("🚀 Running golangci-lint %s with args: %v", version, os.Args[1:])
	runLinter(binaryPath, os.Args[1:])
}

// getCacheDir determines the root directory for storing linter binaries.
// It prioritizes the GOLINT_CACHE environment variable, falling back to a
// "golint" subdirectory within the user's default cache directory.
func getCacheDir() (string, error) {
	if cachePath := os.Getenv("GOLINT_CACHE"); cachePath != "" {
		return cachePath, nil
	}

	userCacheDir, err := os.UserCacheDir()
	if err != nil {
		return "", fmt.Errorf("could not get user cache directory: %w", err)
	}
	return filepath.Join(userCacheDir, "golint"), nil
}

// getLatestVersion fetches the latest release tag name from the GitHub API.
func getLatestVersion() (string, error) {
	resp, err := http.Get(latestReleaseURL)
	if err != nil {
		return "", fmt.Errorf("failed to make request to GitHub API: %w", err)
	}
	defer resp.Body.Close()

	if resp.StatusCode != http.StatusOK {
		return "", fmt.Errorf("bad status from GitHub API: %s", resp.Status)
	}

	var releaseInfo struct {
		TagName string `json:"tag_name"`
	}

	if err := json.NewDecoder(resp.Body).Decode(&releaseInfo); err != nil {
		return "", fmt.Errorf("failed to decode JSON response: %w", err)
	}

	if releaseInfo.TagName == "" {
		return "", fmt.Errorf("could not find tag_name in API response")
	}

	return releaseInfo.TagName, nil
}

// setupLinter handles the download and extraction of the specified linter version.
func setupLinter(version, cacheDir string) error {
	// Determine OS and architecture for the download URL.
	goos := runtime.GOOS
	goarch := runtime.GOARCH

	// The version number in the filename does not have the 'v' prefix.
	versionNum := strings.TrimPrefix(version, "v")
	downloadURL := fmt.Sprintf(downloadURLTmpl, githubRepo, version, versionNum, goos, goarch)
	log.Printf("Downloading from %s", downloadURL)

	// Perform the HTTP GET request.
	resp, err := http.Get(downloadURL)
	if err != nil {
		return fmt.Errorf("failed to download from %s: %w", downloadURL, err)
	}
	defer resp.Body.Close()

	if resp.StatusCode != http.StatusOK {
		return fmt.Errorf("bad status while downloading archive (version %s, os %s, arch %s): %s", version, goos, goarch, resp.Status)
	}

	// Extract the binary from the downloaded .tar.gz archive stream.
	return extractTarGz(resp.Body, cacheDir, version)
}

// extractTarGz decompresses a .tar.gz stream and extracts the golangci-lint binary
// to the correct versioned cache directory.
func extractTarGz(stream io.Reader, cacheDir, version string) error {
	gzr, err := gzip.NewReader(stream)
	if err != nil {
		return fmt.Errorf("could not create gzip reader: %w", err)
	}
	defer gzr.Close()

	tr := tar.NewReader(gzr)

	// Iterate through the files in the archive.
	for {
		header, err := tr.Next()
		if err == io.EOF {
			break // End of archive.
		}
		if err != nil {
			return fmt.Errorf("error reading tar header: %w", err)
		}

		// The binary is inside a folder, e.g., "golangci-lint-1.58.1-linux-amd64/golangci-lint".
		// We just need to find the file that is the binary itself.
		if header.Typeflag == tar.TypeReg && filepath.Base(header.Name) == "golangci-lint" {
			log.Printf("Found binary in archive: %s", header.Name)

			// Create the destination directory for this specific version.
			versionDir := filepath.Join(cacheDir, version)
			if err := os.MkdirAll(versionDir, 0755); err != nil {
				return fmt.Errorf("could not create version directory %s: %w", versionDir, err)
			}

			// Create the destination file for the binary.
			destPath := filepath.Join(versionDir, "golangci-lint")
			outFile, err := os.Create(destPath)
			if err != nil {
				return fmt.Errorf("could not create destination file %s: %w", destPath, err)
			}
			defer outFile.Close()

			// Copy the file contents from the archive to the destination file.
			if _, err := io.Copy(outFile, tr); err != nil {
				return fmt.Errorf("could not copy binary contents: %w", err)
			}

			// Make the file executable.
			if err := os.Chmod(destPath, 0755); err != nil {
				return fmt.Errorf("could not make binary executable: %w", err)
			}

			log.Printf("Successfully extracted binary to %s", destPath)
			return nil // We found and extracted the binary, so we can exit successfully.
		}
	}

	return fmt.Errorf("golangci-lint binary not found in the downloaded archive")
}

// runLinter executes the linter binary at the given path with the provided arguments.
// It pipes stdin, stdout, and stderr, and exits with the same status code as the linter.
func runLinter(binaryPath string, args []string) {
	cmd := exec.Command(binaryPath, args...)
	cmd.Stdout = os.Stdout
	cmd.Stderr = os.Stderr
	cmd.Stdin = os.Stdin

	if err := cmd.Run(); err != nil {
		// If the command fails, we try to propagate its exit code.
		if exitError, ok := err.(*exec.ExitError); ok {
			os.Exit(exitError.ExitCode())
		}
		// If we can't get a specific exit code, log the error and exit with a generic code 1.
		log.Printf("❌ Error running linter: %v", err)
		os.Exit(1)
	}

	// Exit with 0 on success.
	os.Exit(0)
}
