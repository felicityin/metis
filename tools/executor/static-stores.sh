# Source within a local acceptance run and call m7_stop_stores in its cleanup.
# The local origin and mirror have separate object data and process lifetimes.
m7_store_ids=()
m7_stop_stores() {
  local id
  for id in "${m7_store_ids[@]}"; do docker stop "$id" >/dev/null; done
  m7_store_ids=()
}
m7_start_store() {
  local var=$1 id endpoint
  id=$(docker run --rm -d -e SERVICES=s3 -p 127.0.0.1::4566 ghcr.io/islishude/rustack:v0.0.1) || return 1
  m7_store_ids+=("$id")
  endpoint=http://$(docker port "$id" 4566/tcp)
  curl -fsS --retry 10 --retry-connrefused --retry-delay 1 "$endpoint/_health/ready" >/dev/null || return 1
  aws --endpoint-url "$endpoint" s3api create-bucket --bucket "$M7_BUCKET" >/dev/null || return 1
  # Only the local acceptance bucket serves public GET requests.
  aws --endpoint-url "$endpoint" s3api put-bucket-policy --bucket "$M7_BUCKET" \
    --policy "{\"Version\":\"2012-10-17\",\"Statement\":[{\"Effect\":\"Allow\",\"Principal\":\"*\",\"Action\":\"s3:GetObject\",\"Resource\":\"arn:aws:s3:::$M7_BUCKET/*\"}]}" || return 1
  printf -v "$var" '%s' "$endpoint"
  export "$var"
}
export AWS_ACCESS_KEY_ID=test AWS_SECRET_ACCESS_KEY=test AWS_DEFAULT_REGION=us-east-1
unset AWS_SESSION_TOKEN AWS_PROFILE
export M7_BUCKET=metis-m7-data
if ! m7_start_store M7_ORIGIN || ! m7_start_store M7_MIRROR; then
  m7_stop_stores
  return 1
fi
