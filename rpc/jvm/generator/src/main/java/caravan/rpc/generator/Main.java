package caravan.rpc.generator;

import java.util.Arrays;

/**
 * The program {@code caravan-rpc-generator}:
 *
 * <pre>
 * caravan-rpc-generator generate [--caller] [--check] [--package &lt;name&gt;] [--output &lt;directory&gt;] &lt;name.interface.json&gt;...
 * </pre>
 *
 * It writes {@code <Interface>.java} for each description, beside it unless {@code --output} names
 * another directory; the package is the directory's name unless {@code --package} names one. See
 * {@link Generate} for what it refuses and how it writes.
 */
public final class Main {
  private Main() {}

  public static void main(String[] args) {
    System.exit(Generate.run(Arrays.asList(args), System.err, FileOps.REAL));
  }
}
