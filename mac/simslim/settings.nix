# What simslim's watch agent slims, on the mac studio (./default.nix) and in
# the CI VMs whose image profile lists the "simslim" tool
# (mac/ci/image-setup). One copy for both, so a test that passes on a
# session's simulator meets the same services in CI.
{
  # The simslim categories (`simslim profiles`) left on. Cut's friend finder
  # reads Contacts (pim) and its image picker uses Photos.
  except = [ "pim" "photos" ];

  # How often the agent lists the simulators. A new one it slims at once,
  # whatever this says; one that booted before that waits for the next scan.
  intervalSeconds = 3;
}
