#!/bin/bash
# Validate cluster names in Experiment YAML files
# Ensures all targetClusters references match known cluster names
# Usage: ./test/validate-cluster-names.sh

set -e

# Known valid cluster names (extend as your infrastructure grows)
KNOWN_CLUSTERS=(
  "default-cluster"
  "us-west-1"
  "us-west-2"
  "us-east-1"
  "us-east-2"
  "eu-central-1"
  "eu-west-1"
  "ap-south-1"
  "ap-southeast-1"
  "ap-northeast-1"
  "staging-eu"
)

# Color output
RED='\033[0;31m'
GREEN='\033[0;32m'
YELLOW='\033[1;33m'
NC='\033[0m' # No Color

# Validation results
ERRORS=0
WARNINGS=0

# Function to check if cluster name is known
is_known_cluster() {
  local cluster=$1
  for known in "${KNOWN_CLUSTERS[@]}"; do
    if [ "$cluster" = "$known" ]; then
      return 0
    fi
  done
  return 1
}

# Function to validate YAML file
validate_file() {
  local file=$1
  local line_num=0
  local in_target_clusters=false
  local cluster_name=""

  while IFS= read -r line; do
    line_num=$((line_num + 1))

    # Check if we're entering targetClusters section
    if [[ $line =~ ^[[:space:]]*targetClusters:[[:space:]]*$ ]]; then
      in_target_clusters=true
      continue
    fi

    # If we were in targetClusters and line doesn't start with spaces followed by dash, we've exited
    if $in_target_clusters && [[ ! $line =~ ^[[:space:]]*- ]] && [[ ! $line =~ ^[[:space:]]*$ ]]; then
      in_target_clusters=false
      continue
    fi

    # Extract cluster name from "- cluster-name" format
    if $in_target_clusters && [[ $line =~ ^[[:space:]]*-[[:space:]]+(.+)$ ]]; then
      cluster_name="${BASH_REMATCH[1]}"
      cluster_name=$(echo "$cluster_name" | xargs) # Trim whitespace
      cluster_name="${cluster_name#\"}" # Remove leading quote
      cluster_name="${cluster_name%\"}" # Remove trailing quote

      if [ -z "$cluster_name" ]; then
        continue
      fi

      if is_known_cluster "$cluster_name"; then
        echo -e "${GREEN}✓${NC} $file:$line_num - Cluster '$cluster_name' is valid"
      else
        echo -e "${RED}✗${NC} $file:$line_num - Unknown cluster '$cluster_name'"
        echo "   Valid clusters: ${KNOWN_CLUSTERS[@]}"
        ERRORS=$((ERRORS + 1))
      fi
    fi
  done < "$file"
}

# Main validation logic
echo "Validating cluster names in Experiment YAML files..."
echo "Known clusters: ${KNOWN_CLUSTERS[@]}"
echo ""

# Find all YAML files with targetClusters
found_files=false
while IFS= read -r file; do
  if grep -q "targetClusters" "$file"; then
    found_files=true
    echo "Checking $file..."
    validate_file "$file"
  fi
# Files named invalid-*.yaml are deliberately invalid samples (expo lint and the
# controller are expected to reject them), so they are not checked here.
done < <(find . -type f \( -name "*.yaml" -o -name "*.yml" \) | grep -v ".git" | grep -v "/invalid-[^/]*$" | sort)

if [ "$found_files" = false ]; then
  echo -e "${YELLOW}⚠${NC}  No YAML files with targetClusters found"
fi

echo ""
if [ $ERRORS -eq 0 ]; then
  echo -e "${GREEN}✓ Validation passed - all cluster names are valid${NC}"
  exit 0
else
  echo -e "${RED}✗ Validation failed - $ERRORS error(s) found${NC}"
  exit 1
fi
