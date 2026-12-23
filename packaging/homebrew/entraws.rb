class Entraws < Formula
  desc "Sign in to AWS through Microsoft Entra ID in your own browser"
  homepage "https://github.com/itsthangtran/entraws"
  url "https://github.com/itsthangtran/entraws/archive/refs/tags/v@VERSION@.tar.gz"
  sha256 "@SHA256@"
  license "MIT"

  depends_on "go" => :build

  def install
    ENV["CGO_ENABLED"] = "0"
    ldflags = "-s -w -X github.com/itsthangtran/entraws/internal/cli.version=#{version}"
    system "go", "build", *std_go_args(ldflags:)
  end

  def caveats
    <<~EOS
      entraws needs Google Chrome, Microsoft Edge or another Chromium browser.
      To connect your AWS profiles to it, run:
        entraws setup
    EOS
  end

  test do
    assert_equal version.to_s, shell_output("#{bin}/entraws --version").strip
    (testpath/"config").write <<~INI
      [profile work]
      azure_tenant_id = example.com
      azure_app_id_uri = https://example.com/app
    INI
    ENV["AWS_CONFIG_FILE"] = testpath/"config"
    assert_match "work: would use entraws", shell_output("#{bin}/entraws setup --dry-run")
  end
end
