class Raf < Formula
  desc "Reactive Agent Filesystem for Pi Durable"
  homepage "https://github.com/chativy/raf"
  url "https://github.com/chativy/raf/releases/download/v0.1.0/chativy-raf-0.1.0.tgz"
  sha256 "e8cc3b7378e7d0c616d63f5af123f6933fae014a3d3f6dfe01d77be6f07ecb1c"
  license :cannot_represent

  depends_on :macos
  depends_on "node"

  def install
    system "npm", "install", *std_npm_args
    libexec.install Dir["*"]
    chmod 0755, libexec/"raf"
    bin.install_symlink libexec/"raf"
  end

  def caveats
    <<~EOS
      The root-owned execution helper is installed automatically with a sudo
      prompt on the first `raf mount`. To preinstall it:
        sudo #{HOMEBREW_PREFIX}/bin/raf install-helper
    EOS
  end

  test do
    assert_match "Usage:", shell_output("#{bin}/raf help")
  end
end
