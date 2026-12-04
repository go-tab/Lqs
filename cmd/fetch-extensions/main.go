package main

import (
	"archive/tar"
	"compress/gzip"
	"database/sql"
	"flag"
	"fmt"
	"io"
	"log"
	"net/http"
	"os"
	"path"
	"path/filepath"
	"runtime"
	"strings"

	_ "github.com/duckdb/duckdb-go/v2"
)

type knownExtension struct {
	file string
	url  func(version, platform string) string
}

var knownExtensions = map[string]knownExtension{
	"mysql": {
		file: "mysql_scanner",
		url:  coreURL("mysql_scanner"),
	},
	"postgres_scanner": {
		file: "postgres_scanner",
		url:  coreURL("postgres_scanner"),
	},
	"excel": {
		file: "excel",
		url:  coreURL("excel"),
	},
	// Quack server + httpfs: needed by the standalone DuckDB CLI analysis service.
	"quack": {
		file: "quack",
		url:  coreURL("quack"),
	},
	"httpfs": {
		file: "httpfs",
		url:  coreURL("httpfs"),
	},
	// ODBC scanner is published in the nightly C-API repository, not the stable one.
	"odbc": {
		file: "odbc_scanner",
		url: func(_, platform string) string {
			return fmt.Sprintf("https://nightly-extensions.duckdb.org/v1.2.0/%s/odbc_scanner.duckdb_extension.gz", platform)
		},
	},
}

func coreURL(name string) func(version, platform string) string {
	return func(version, platform string) string {
		return fmt.Sprintf("https://extensions.duckdb.org/%s/%s/%s.duckdb_extension.gz", version, platform, name)
	}
}

func main() {
	target := flag.String("dir", "extensions", "extension root directory")
	list := flag.String("extensions", "mysql,postgres_scanner,excel,quack,httpfs,odbc",
		"comma-separated extensions; append @community for community extensions")
	platform := flag.String("platform", hostPlatform(), "target platform, e.g. linux_amd64, linux_arm64, osx_arm64")
	verifyLoad := flag.Bool("verify-load", true, "try LOAD after download (host platform only)")
	odbcURL := flag.String("odbc-url", "", "override the ODBC extension download URL")
	bundle := flag.String("bundle", "", "optional .tar.gz output containing the version/platform tree")
	flag.Parse()

	if err := validatePlatform(*platform); err != nil {
		log.Fatal(err)
	}
	absolute, err := filepath.Abs(*target)
	if err != nil {
		log.Fatalf("resolve extension dir: %v", err)
	}
	if err := os.MkdirAll(absolute, 0o755); err != nil {
		log.Fatalf("create extension dir: %v", err)
	}

	db, err := sql.Open("duckdb", "")
	if err != nil {
		log.Fatalf("open duckdb: %v", err)
	}
	defer db.Close()

	var version string
	if err := db.QueryRow("SELECT version()").Scan(&version); err != nil {
		log.Fatalf("read duckdb version: %v", err)
	}
	if _, err := db.Exec("SET extension_directory = " + quoteString(absolute)); err != nil {
		log.Fatalf("set extension_directory: %v", err)
	}

	host := hostPlatform()
	fmt.Printf("duckdb %s, target platform %s\n", version, *platform)

	downloaded := make([]knownExtension, 0)
	for _, raw := range strings.Split(*list, ",") {
		spec := strings.TrimSpace(raw)
		if spec == "" {
			continue
		}
		name, source := splitExtension(spec)

		if extension, ok := knownExtensions[name]; ok && source == "" {
			url := extension.url(version, *platform)
			if name == "odbc" && *odbcURL != "" {
				url = *odbcURL
			}
			dest := filepath.Join(absolute, version, *platform, extension.file+".duckdb_extension")
			if err := downloadToFile(url, dest); err != nil {
				log.Fatalf("download %s: %v", name, err)
			}
			downloaded = append(downloaded, extension)
			fmt.Printf("downloaded %-16s -> %s\n", name, dest)
			continue
		}

		if *platform != host {
			log.Fatalf("cannot install %q for %s on a %s host; only the built-in extension list supports cross-platform download", spec, *platform, host)
		}
		if err := installOnHost(db, spec, *odbcURL); err != nil {
			log.Fatalf("install %s: %v", spec, err)
		}
	}

	if *verifyLoad && *platform == host {
		for _, extension := range downloaded {
			if _, err := db.Exec("LOAD " + extension.file); err != nil {
				log.Printf("WARNING: downloaded %s but LOAD failed: %v", extension.file, err)
			}
		}
	}

	fmt.Printf("extension directory: %s\n", absolute)
	if *bundle != "" {
		bundlePath, err := filepath.Abs(*bundle)
		if err != nil {
			log.Fatalf("resolve bundle path: %v", err)
		}
		if err := writeBundle(absolute, bundlePath); err != nil {
			log.Fatalf("write bundle: %v", err)
		}
		fmt.Printf("extension bundle: %s\n", bundlePath)
	}
}

func installOnHost(db *sql.DB, spec, odbcURL string) error {
	name := ""
	install := ""
	cleanup := func() {}

	switch {
	case strings.HasPrefix(spec, "http://") || strings.HasPrefix(spec, "https://"):
		url := spec
		if strings.Contains(url, "odbc_scanner") && odbcURL != "" {
			url = odbcURL
		}
		local, localCleanup, err := downloadExtension(url)
		if err != nil {
			return err
		}
		name, install, cleanup = nameFromURL(url), "INSTALL "+quoteString(local), localCleanup
	case strings.HasSuffix(spec, ".duckdb_extension"):
		if _, err := os.Stat(spec); err != nil {
			return err
		}
		name, install = nameFromURL(spec), "INSTALL "+quoteString(spec)
	default:
		extensionName, source := splitExtension(spec)
		name = extensionName
		install = "INSTALL " + extensionName
		if source != "" {
			install += " FROM " + source
		}
	}
	defer cleanup()

	if _, err := db.Exec(install); err != nil {
		return err
	}
	fmt.Printf("installed %s\n", name)
	return nil
}

func downloadToFile(url, dest string) error {
	response, err := http.Get(url)
	if err != nil {
		return err
	}
	defer response.Body.Close()
	if response.StatusCode != http.StatusOK {
		return fmt.Errorf("GET %s: %s", url, response.Status)
	}

	var reader io.Reader = response.Body
	if strings.HasSuffix(strings.SplitN(url, "?", 2)[0], ".gz") {
		compressed, err := gzip.NewReader(response.Body)
		if err != nil {
			return fmt.Errorf("decompress: %w", err)
		}
		defer compressed.Close()
		reader = compressed
	}

	if err := os.MkdirAll(filepath.Dir(dest), 0o755); err != nil {
		return err
	}
	temporary := dest + ".tmp"
	file, err := os.Create(temporary)
	if err != nil {
		return err
	}
	if _, err := io.Copy(file, reader); err != nil {
		file.Close()
		_ = os.Remove(temporary)
		return err
	}
	if err := file.Close(); err != nil {
		_ = os.Remove(temporary)
		return err
	}
	return os.Rename(temporary, dest)
}

func downloadExtension(url string) (string, func(), error) {
	directory, err := os.MkdirTemp("", "duckdb-extension-*")
	if err != nil {
		return "", func() {}, err
	}
	cleanup := func() { _ = os.RemoveAll(directory) }
	local := filepath.Join(directory, nameFromURL(url)+".duckdb_extension")
	if err := downloadToFile(url, local); err != nil {
		cleanup()
		return "", func() {}, err
	}
	return local, cleanup, nil
}

func writeBundle(root, dest string) error {
	relative, err := filepath.Rel(root, dest)
	if err == nil && relative != ".." && !strings.HasPrefix(relative, ".."+string(os.PathSeparator)) {
		return fmt.Errorf("bundle output must be outside %s", root)
	}
	if err := os.MkdirAll(filepath.Dir(dest), 0o755); err != nil {
		return err
	}

	file, err := os.Create(dest)
	if err != nil {
		return err
	}
	defer file.Close()
	compressed := gzip.NewWriter(file)
	defer compressed.Close()
	archive := tar.NewWriter(compressed)
	defer archive.Close()

	return filepath.Walk(root, func(current string, info os.FileInfo, walkErr error) error {
		if walkErr != nil {
			return walkErr
		}
		relative, err := filepath.Rel(root, current)
		if err != nil || relative == "." {
			return err
		}
		header, err := tar.FileInfoHeader(info, "")
		if err != nil {
			return err
		}
		header.Name = filepath.ToSlash(relative)
		if err := archive.WriteHeader(header); err != nil {
			return err
		}
		if info.IsDir() {
			return nil
		}
		source, err := os.Open(current)
		if err != nil {
			return err
		}
		defer source.Close()
		_, err = io.Copy(archive, source)
		return err
	})
}

func hostPlatform() string {
	osName := runtime.GOOS
	if osName == "darwin" {
		osName = "osx"
	}
	return osName + "_" + runtime.GOARCH
}

func validatePlatform(platform string) error {
	switch platform {
	case "osx_amd64", "osx_arm64", "linux_amd64", "linux_arm64",
		"linux_amd64_musl", "linux_arm64_musl", "windows_amd64":
		return nil
	default:
		return fmt.Errorf("unsupported platform %q", platform)
	}
}

func nameFromURL(value string) string {
	base := path.Base(strings.SplitN(value, "?", 2)[0])
	base = strings.TrimSuffix(base, ".gz")
	base = strings.TrimSuffix(base, ".duckdb_extension")
	return base
}

// splitExtension accepts "name" or "name@community".
func splitExtension(value string) (string, string) {
	name, source, found := strings.Cut(value, "@")
	name = strings.TrimSpace(name)
	if !found {
		return name, ""
	}
	return name, strings.TrimSpace(source)
}

func quoteString(value string) string {
	return `'` + strings.ReplaceAll(value, `'`, `''`) + `'`
}
