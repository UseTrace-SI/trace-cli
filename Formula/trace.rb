class Trace < Formula
  desc "Local coding-agent history and rewind"
  homepage "https://usetrace.si"
  version "0.0.1"
  version_scheme 1
  license "Apache-2.0"

  on_macos do
    on_arm do
      url "https://usetrace.si/downloads/v0.0.1/trace_0.0.1_darwin_arm64.tar.gz"
      sha256 "39148836950a4d304ec8117fba9f3d06e00e7e97a2a593c06bb72310d60ea16e"
    end
    on_intel do
      url "https://usetrace.si/downloads/v0.0.1/trace_0.0.1_darwin_amd64.tar.gz"
      sha256 "9dba3352beb1f5f67fdd0d23353f24339b910c4a38656488cd0127bc3e59a662"
    end
  end

  on_linux do
    on_arm do
      url "https://usetrace.si/downloads/v0.0.1/trace_0.0.1_linux_arm64.tar.gz"
      sha256 "9f17fe6058c87336448d0da390127c7a3407039e361a817359c1cecdcb4cb87b"
    end
    on_intel do
      url "https://usetrace.si/downloads/v0.0.1/trace_0.0.1_linux_amd64.tar.gz"
      sha256 "50303bf60e261746010a8c9130b6877fd5c40d3f2cf6e926783e87b056aa3a2a"
    end
  end

  def install
    bin.install "trace", "trace-brain", "trace-graph"
    bin.install_symlink bin/"trace" => "trc"
    generate_completions_from_executable(bin/"trace", "completion")
    generate_completions_from_executable(bin/"trace-brain", "completion")
    generate_completions_from_executable(bin/"trace-graph", "completion")
  end

  test do
    assert_match version.to_s, shell_output("#{bin}/trace version")
    assert_match version.to_s, shell_output("#{bin}/trace-brain version")
    assert_match version.to_s, shell_output("#{bin}/trace-graph version")
  end
end
