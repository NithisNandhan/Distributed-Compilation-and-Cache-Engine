package dag

import (
	"bufio"
	"os"
	"path/filepath"
	"strings"
)

type Node struct {
	FilePath     string
	Dependencies []string
}

func ParseIncludes(filePath string) ([]string, error) {
	file, err := os.Open(filePath)
	if err != nil {
		return nil, err
	}
	defer file.Close()

	var includes []string

	scanner := bufio.NewScanner(file)

	for scanner.Scan() {
		line := strings.TrimSpace(scanner.Text())

		if !strings.HasPrefix(line, "#include") {
			continue
		}

		start := strings.Index(line, "<")
		end := strings.Index(line, ">")

		if start != -1 && end > start {
			includes = append(includes, line[start+1:end])
			continue
		}

		start = strings.Index(line, "\"")
		if start != -1 {
			end = strings.Index(line[start+1:], "\"")

			if end != -1 {
				includes = append(
					includes,
					line[start+1:start+1+end],
				)
			}
		}
	}

	return includes, scanner.Err()
}

func BuildNode(filePath string) (Node, error) {
	includes, err := ParseIncludes(filePath)
	if err != nil {
		return Node{}, err
	}

	var dependencies []string

	baseDir := filepath.Dir(filePath)

	for _, include := range includes {
		if !strings.HasSuffix(include, ".h") {
			continue
		}

		dependencyPath := filepath.Join(baseDir, include)

		if _, err := os.Stat(dependencyPath); err == nil {
			dependencies = append(dependencies, dependencyPath)
		}
	}

	return Node{
		FilePath:     filePath,
		Dependencies: dependencies,
	}, nil
}