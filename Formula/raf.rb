class Raf < Formula
  desc "Reactive Agent Filesystem for Pi Durable"
  homepage "https://github.com/chativy/raf"
  url "https://github.com/chativy/raf/releases/download/v0.1.0/chativy-raf-0.1.0.tgz"
  sha256 "50691f4fe6746e68d4bb1b83fb790824b81d46c172641e757b5b91dbbcc9a1c2"
  license "MIT"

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
