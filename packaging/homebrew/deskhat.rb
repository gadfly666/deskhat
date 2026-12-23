# Homebrew formula for deskhat, published in the gadfly666/homebrew-tap repo
# as Formula/deskhat.rb. scripts/release.sh fills in url and sha256.
class Deskhat < Formula
  desc "Give each workspace folder its own git hosting account"
  homepage "https://github.com/gadfly666/deskhat"
  url "https://github.com/gadfly666/deskhat/archive/refs/tags/v0.0.0.tar.gz"
  sha256 "0000000000000000000000000000000000000000000000000000000000000000"
  license "MIT"
  head "https://github.com/gadfly666/deskhat.git", branch: "main"

  depends_on "go" => :build

  def install
    system "go", "build", *std_go_args(ldflags: "-s -w -X main.version=v#{version}")
  end

  def caveats
    <<~EOS
      To make gh and glab use each workspace's account, run once:
        deskhat shim install
    EOS
  end

  test do
    assert_match "deskhat v#{version}", shell_output("#{bin}/deskhat --version")
  end
end
