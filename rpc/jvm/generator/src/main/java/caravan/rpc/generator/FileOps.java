package caravan.rpc.generator;

import java.io.IOException;
import java.io.OutputStream;
import java.nio.file.AtomicMoveNotSupportedException;
import java.nio.file.FileAlreadyExistsException;
import java.nio.file.Files;
import java.nio.file.LinkOption;
import java.nio.file.Path;
import java.nio.file.StandardCopyOption;
import java.nio.file.StandardOpenOption;
import java.nio.file.attribute.PosixFileAttributeView;
import java.security.SecureRandom;
import java.util.HexFormat;

/** The writes the command makes, apart so that a test can make one of them fail. */
interface FileOps {
  /**
   * Writes {@code bytes} to a new file beside {@code destination}, with a name of its own, and
   * returns its path. When it fails, the file it made is gone again; a file it did not make is
   * never touched.
   */
  Path prepare(Path destination, byte[] bytes) throws IOException;

  /** Renames {@code temporary} over {@code destination}, in one step where the file system can. */
  void replace(Path temporary, Path destination) throws IOException;

  /** Deletes {@code path} if it is there. */
  void delete(Path path) throws IOException;

  /** How {@link #real} puts the bytes into the file it made, apart so that a test can fail after the first bytes. */
  interface Sink {
    void write(OutputStream out, byte[] bytes) throws IOException;
  }

  /** The real file system. */
  FileOps REAL = real(OutputStream::write);

  /** The real file system, writing a new file's bytes through {@code sink}. */
  static FileOps real(Sink sink) {
    SecureRandom random = new SecureRandom();
    return new FileOps() {
      @Override
      public Path prepare(Path destination, byte[] bytes) throws IOException {
        Path directory = destination.getParent();
        for (int attempt = 0; ; attempt++) {
          byte[] name = new byte[6];
          random.nextBytes(name);
          Path temporary = directory.resolve(".caravan-rpc-generator-" + HexFormat.of().formatHex(name) + ".tmp");
          OutputStream out;
          try {
            // Exclusive: a name another process holds is never taken over, and never removed.
            out = Files.newOutputStream(temporary, StandardOpenOption.CREATE_NEW, StandardOpenOption.WRITE);
          } catch (FileAlreadyExistsException e) {
            if (attempt < 8) {
              continue;
            }
            throw e;
          }
          // From here the file is this run's: any failure removes it before it is reported.
          try {
            try (out) {
              sink.write(out, bytes);
            }
            // A file that was there keeps its permissions.
            PosixFileAttributeView view = Files.getFileAttributeView(destination, PosixFileAttributeView.class, LinkOption.NOFOLLOW_LINKS);
            if (view != null && Files.isRegularFile(destination, LinkOption.NOFOLLOW_LINKS)) {
              Files.setPosixFilePermissions(temporary, view.readAttributes().permissions());
            }
          } catch (IOException | RuntimeException | Error e) {
            try {
              Files.deleteIfExists(temporary);
            } catch (IOException | RuntimeException again) {
              e.addSuppressed(again);
            }
            throw e;
          }
          return temporary;
        }
      }

      @Override
      public void replace(Path temporary, Path destination) throws IOException {
        try {
          Files.move(temporary, destination, StandardCopyOption.ATOMIC_MOVE, StandardCopyOption.REPLACE_EXISTING);
        } catch (AtomicMoveNotSupportedException e) {
          Files.move(temporary, destination, StandardCopyOption.REPLACE_EXISTING);
        }
      }

      @Override
      public void delete(Path path) throws IOException {
        Files.deleteIfExists(path);
      }
    };
  }
}
