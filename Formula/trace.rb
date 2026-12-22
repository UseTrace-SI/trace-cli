class Trace < Formula
  desc "Local coding-agent history and rewind"
  homepage "https://usetrace.si"
  version "0.0.3"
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
      url "https://usetrace.si/downloads/v0.0.3/trace_0.0.3_darwin_arm64.tar.gz"
      sha256 "0d3fb37ed46483da1024cbd47a2230b70e9dc8ae08b625db7eef30f5bb5ef527"
    end
    on_intel do
      url "https://usetrace.si/downloads/v0.0.3/trace_0.0.3_darwin_amd64.tar.gz"
      sha256 "65ac1d616d7b21a2306eb0ba5c5507a9c94885ceb809543b4cc9f94ce3efed48"
    end
  end

  on_linux do
    on_arm do
      url "https://usetrace.si/downloads/v0.0.3/trace_0.0.3_linux_arm64.tar.gz"
      sha256 "d67b13eddf42e3c8cbac8c672530dfa5a1f838450ede262d9872aaefb648e354"
    end
    on_intel do
      url "https://usetrace.si/downloads/v0.0.3/trace_0.0.3_linux_amd64.tar.gz"
      sha256 "a9a18973598dd077c519ae1d5ba4632ed20805b25bcea9c83731e20a5d499b6c"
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
