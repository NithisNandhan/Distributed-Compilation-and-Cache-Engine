package dag

import (
	"bufio"
	"os"
	"strings"
)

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
		if strings.HasPrefix(line, "#include") {
			includes = append(includes, line)
		}
	}
	return includes, scanner.Err()
}