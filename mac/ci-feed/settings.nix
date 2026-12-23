# Where mac/ci-feed's files are, read by its own default.nix and by
# mac/diag-mcp's, whose collector writes the feed.
{
  # Root's, 755: feed.json, which the collector writes and anyone can read.
  feedDir = "/var/db/mac-ci-feed";
  # _cifeed's: the server's own key, 600, and its public half, 644.
  keyDir = "/var/db/mac-ci-feed/key";
  # docs/mac-studio.md, "The network": the Studio's LAN address, as
  # mac/beszel listens on, and the port after Beszel's 45876.
  lanAddress = "192.168.40.2";
  port = 45877;
}
