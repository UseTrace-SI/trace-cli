class Trace < Formula
  desc "Local coding-agent history and rewind"
  homepage "https://usetrace.si"
  version "0.0.2"
  license "Apache-2.0"
  version_scheme 1

  livecheck do
    url "https://usetrace.si/stack.json"
    strategy :json do |json|
      json["version"]
    end
  end

  on_macos do
    on_arm do
      url "https://usetrace.si/downloads/v0.0.2/trace_0.0.2_darwin_arm64.tar.gz"
      sha256 "a7d831994bb7bf05c4da100966a7ca0ae50865bfaf78c538256086b6b2e5c9e7"
    end
    on_intel do
      url "https://usetrace.si/downloads/v0.0.2/trace_0.0.2_darwin_amd64.tar.gz"
      sha256 "daefaf93581be26ba684d2352cc92aa5ce18b3942be9207485f63e635a0e3da6"
    end
  end

  on_linux do
    on_arm do
      url "https://usetrace.si/downloads/v0.0.2/trace_0.0.2_linux_arm64.tar.gz"
      sha256 "0d53b4dd21f45726ea617375e4af67c1fcbefb4197dc8fda4a856d23cefc3a93"
    end
    on_intel do
      url "https://usetrace.si/downloads/v0.0.2/trace_0.0.2_linux_amd64.tar.gz"
      sha256 "09a93130ff62934581aebb2a772cd802091a87640909fa0d9fc904385434800a"
    end
  end

  def install
    bin.install "trace", "trace-brain", "trace-graph"
    bin.install_symlink bin/"trace" => "trc"
    prefix.install "THIRD_PARTY_NOTICES"
    generate_completions_from_executable(bin/"trace", "completion")
    generate_completions_from_executable(bin/"trace-brain", "completion")
    generate_completions_from_executable(bin/"trace-graph", "completion")
  end

  test do
    assert_match version.to_s, shell_output("#{bin}/trace version")
    assert_match version.to_s, shell_output("#{bin}/trc version")
    assert_match version.to_s, shell_output("#{bin}/trace-brain version")
    assert_match version.to_s, shell_output("#{bin}/trace-graph version")
  end
end
